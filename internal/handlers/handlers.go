// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/domain"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/auth"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/fault"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/web"
)

type server struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	s := &server{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)

	app.Page("GET /excursions", auth.Viewer, s.excursionList)
	app.Page("GET /excursions/export.csv", auth.Viewer, s.excursionExport)
	app.Page("GET /excursions/{id}", auth.Viewer, s.excursionView)
	app.Page("POST /excursions/{id}/acknowledge", auth.Operator, s.excursionAcknowledge)
	app.Page("POST /excursions/{id}/assess", auth.Operator, s.excursionAssess)
	app.Page("POST /excursions/{id}/decide", auth.Supervisor, s.excursionDecide)

	app.Page("GET /rooms", auth.Viewer, s.roomList)
	app.Page("GET /rooms/new", auth.Supervisor, s.roomNew)
	app.Page("POST /rooms/new", auth.Supervisor, s.roomSave)
	app.Page("GET /rooms/{id}", auth.Viewer, s.roomView)
	app.Page("GET /rooms/{id}/edit", auth.Supervisor, s.roomEdit)
	app.Page("POST /rooms/{id}/edit", auth.Supervisor, s.roomSave)
	app.Page("POST /rooms/{id}/state", auth.Operator, s.roomState)

	app.Page("GET /points", auth.Viewer, s.pointList)
	app.Page("GET /points/new", auth.Supervisor, s.pointNew)
	app.Page("POST /points/new", auth.Supervisor, s.pointSave)
	app.Page("GET /points/{id}", auth.Viewer, s.pointView)
	app.Page("GET /points/{id}/edit", auth.Supervisor, s.pointEdit)
	app.Page("POST /points/{id}/edit", auth.Supervisor, s.pointSave)
	app.Page("GET /points/{id}/days.csv", auth.Viewer, s.pointDays)
	app.Page("GET /points/{id}/readings", auth.Viewer, s.readingList)
	app.Page("POST /points/{id}/readings", auth.Operator, s.readingAdd)
	app.Page("GET /points/{id}/readings.csv", auth.Viewer, s.readingExport)
	app.Page("POST /points/{id}/reject", auth.Supervisor, s.readingReject)
	app.Page("GET /import", auth.Operator, s.importForm)
	app.Page("POST /import", auth.Operator, s.importSave)

	app.Page("GET /classes", auth.Viewer, s.classList)
	app.Page("GET /classes/new", auth.Supervisor, s.classNew)
	app.Page("POST /classes/new", auth.Supervisor, s.classSave)
	app.Page("GET /classes/{id}/edit", auth.Supervisor, s.classEdit)
	app.Page("POST /classes/{id}/edit", auth.Supervisor, s.classSave)

	app.Page("GET /lots", auth.Viewer, s.lotList)
	app.Page("GET /lots/export.csv", auth.Viewer, s.lotExport)
	app.Page("GET /lots/new", auth.Operator, s.lotNew)
	app.Page("POST /lots/new", auth.Operator, s.lotSave)
	app.Page("GET /lots/{id}", auth.Viewer, s.lotView)
	app.Page("POST /lots/{id}/end", auth.Operator, s.lotEnd)

	app.Page("GET /tests", auth.Viewer, s.testList)
	app.Page("GET /tests/export.csv", auth.Viewer, s.testExport)
	app.Page("GET /tests/new", auth.Operator, s.testNew)
	app.Page("POST /tests/new", auth.Operator, s.testSave)
	app.Page("GET /tests/{id}", auth.Viewer, s.testView)
	app.Page("POST /tests/{id}/samples", auth.Operator, s.sampleAdd)
	app.Page("POST /samples/{id}/delete", auth.Operator, s.sampleDrop)
	app.Page("POST /tests/{id}/submit", auth.Operator, s.testSubmit)
	app.Page("POST /tests/{id}/decide", auth.Supervisor, s.testDecide)

	app.Page("GET /reports", auth.Viewer, s.reports)
	app.Page("GET /reports/export.csv", auth.Viewer, s.reportExport)
	app.Page("GET /settings", auth.Supervisor, s.settingsForm)
	app.Page("POST /settings", auth.Supervisor, s.settingsSave)

	app.API("POST /api/v1/readings", auth.Operator, s.apiReadings)
	app.API("GET /api/v1/rooms", auth.Viewer, s.apiRooms)
	app.API("GET /api/v1/excursions", auth.Viewer, s.apiExcursions)
	app.API("POST /api/v1/lots", auth.Operator, s.apiLotStart)
	app.API("POST /api/v1/lots/end", auth.Operator, s.apiLotEnd)
}

// recordForm is the data of an add or edit page.
type recordForm struct {
	F      *web.Form
	New    bool
	Title  string
	Action string
	Back   string
}

// formFault turns form errors into a message for forms that have no page of
// their own.
func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func path(format string, id int64) string { return fmt.Sprintf(format, id) }

// optionalID reads the ID of an edit page; pages that add a record have none.
func optionalID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

func exportLink(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

func whole(n int64) string { return strconv.FormatInt(n, 10) }

func optional(v float64) string {
	if v == 0 {
		return ""
	}
	return web.FormatFloat(v)
}

// limit writes a limit that may be missing; 0 is a limit too.
func limit(v *float64) string {
	if v == nil {
		return ""
	}
	return web.FormatFloat(*v)
}

func rounded(v float64) string { return web.FormatFloat(math.Round(v*1000) / 1000) }

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func filled(c *web.Ctx, names ...string) *web.Form {
	v := map[string]string{}
	for _, n := range names {
		v[n] = c.Query(n)
	}
	return web.NewForm(v)
}

func contains(text, q string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(q))
}

func options(list []domain.Cause) []web.Option {
	out := make([]web.Option, 0, len(list))
	for _, x := range list {
		out = append(out, web.Option{Value: x.Key, Label: x.Name})
	}
	return out
}

func stateOptions() []web.Option {
	var out []web.Option
	for _, x := range []string{domain.Operation, domain.Rest, domain.Shut} {
		out = append(out, web.Option{Value: x, Label: domain.StateNames[x]})
	}
	return out
}

type due struct {
	Name  string
	Link  string
	What  string
	Date  time.Time
	State string // soon, over, never or failed
}

type dashboardPage struct {
	Rooms    []domain.RoomRow
	Cascade  []domain.Step
	Excs     []domain.ExcursionRow
	Due      []due
	Ready    int
	Beyond   int // rooms with a value beyond a limit
	Silent   int // points without current data
	Waiting  int // excursions that wait for an approval
	Lots     int
	Outdated int
}

func (s *server) dashboard(c *web.Ctx) error {
	var d dashboardPage
	rooms, err := s.svc.Rooms()
	if err != nil {
		return err
	}
	for _, r := range rooms {
		if !r.Active {
			continue
		}
		d.Rooms = append(d.Rooms, r)
		d.Lots += len(r.Lots)
		if r.Ready() {
			d.Ready++
		}
		if x := r.Status(); x == "Action limit" || x == "Alert limit" {
			d.Beyond++
		}
		if r.TestState != "valid" && r.TestState != "none" {
			d.Due = append(d.Due, due{r.Code, path("/rooms/%d", r.ID), "Classification", r.TestDue, r.TestState})
		}
		for _, p := range r.Points {
			if r.State != domain.Shut && (p.Silent || !p.Seen) {
				d.Silent++
			}
			if p.CalState == "over" || p.CalState == "soon" {
				d.Due = append(d.Due, due{p.Code, path("/points/%d", p.ID), "Calibration", p.CalDue, p.CalState})
			}
		}
	}
	for _, x := range d.Due {
		if x.State != "soon" {
			d.Outdated++
		}
	}
	sort.SliceStable(d.Due, func(a, b int) bool { return d.Due[a].Date.Before(d.Due[b].Date) })
	d.Cascade = domain.Cascade(d.Rooms)
	if d.Excs, err = s.svc.Excursions("", ""); err != nil {
		return err
	}
	for _, e := range d.Excs {
		if e.Status == domain.Assessed {
			d.Waiting++
		}
	}
	return c.Render("dashboard", "Dashboard", d)
}

var excursionStatuses = []web.Option{{Value: domain.Open, Label: "Open"}, {Value: domain.Acknowledged, Label: "Acknowledged"}, {Value: domain.Assessed, Label: "Waiting for approval"}, {Value: domain.Closed, Label: "Closed"}, {Value: "all", Label: "All"}}

func (s *server) excursionList(c *web.Ctx) error {
	list, err := s.svc.Excursions(c.Query("status"), c.Query("q"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("excursions", "Excursions", struct {
		F        *web.Form
		Statuses []web.Option
		Rows     []domain.ExcursionRow
		Pager    web.Pager
		Export   string
	}{filled(c, "status", "q"), excursionStatuses, rows, pager, exportLink(c, "/excursions/export.csv")})
}

func level(n int64) string {
	if n == 2 {
		return "action"
	}
	return "alert"
}

func lotCodes(list []domain.Lot) []string {
	out := make([]string, 0, len(list))
	for _, l := range list {
		out = append(out, l.Code)
	}
	return out
}

func (s *server) excursionExport(c *web.Ctx) error {
	list, err := s.svc.Excursions(c.Query("status"), c.Query("q"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, e := range list {
		end := ""
		if e.Ended {
			end = stamp(e.Last)
		}
		rows = append(rows, []string{e.No(), e.Room.Code, e.Point.Code, e.Point.Kind, level(e.Level), stamp(e.From), end, rounded(e.Length().Minutes()), whole(e.Times), rounded(e.Worst), rounded(e.Limit), e.Point.Unit(),
			e.Status, strings.Join(lotCodes(e.Lots), ", "), e.CauseName(), e.ImpactName(), e.Text, e.Action, e.AssessBy, stamp(e.AssessAt), e.ApproveBy, stamp(e.ApproveAt)})
	}
	return c.CSV("excursions.csv", []string{"excursion", "room", "point", "kind", "level", "from", "until", "minutes", "times", "worst", "limit", "unit",
		"status", "lots", "cause", "impact", "reason", "action", "assessed_by", "assessed_at", "approved_by", "approved_at"}, rows)
}

type excursionPage struct {
	domain.ExcursionPage
	Chart   chart
	Ack     *web.Form
	Assess  *web.Form
	Causes  []web.Option
	Impacts []web.Option
	Mine    bool // assessed by the person who looks at it
}

func (s *server) excursionData(c *web.Ctx, id int64) (excursionPage, error) {
	p, err := s.svc.ExcursionByID(id)
	if err != nil {
		return excursionPage{}, err
	}
	d := excursionPage{ExcursionPage: p, Causes: options(domain.Causes), Impacts: options(domain.Impacts), Mine: p.AssessBy == c.Actor()}
	d.Chart = draw(p.From, p.To, time.Duration(p.Point.Gap)*time.Minute, p.Limits, p.Readings)
	d.Ack = web.NewForm(map[string]string{"plan": p.Plan})
	d.Assess = web.NewForm(map[string]string{"cause": p.Cause, "impact": p.Impact, "text": p.Text, "action": p.Action})
	return d, nil
}

func (s *server) excursionView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.excursionData(c, id)
	if err != nil {
		return err
	}
	return c.Render("excursion", d.No(), d)
}

func (s *server) excursionAcknowledge(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	plan := f.Text("plan", "Plan", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Acknowledge(c.Actor(), id, plan); err != nil {
		return err
	}
	return c.Redirect(path("/excursions/%d", id), "ok", "Acknowledged.")
}

func (s *server) excursionAssess(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	cause, impact := f.Text("cause", "Cause", 20, true), f.Text("impact", "Effect", 20, true)
	reason, action := f.Text("text", "Reason", 2000, true), f.Text("action", "What was done", 2000, true)
	if f.OK() {
		closed, err := s.svc.Assess(c.Actor(), id, cause, impact, reason, action)
		if err == nil {
			msg := "Assessed. A quality manager must approve it now."
			if closed {
				msg = "Assessed and closed. The action limit was not passed, so no approval is needed."
			}
			return c.Redirect(path("/excursions/%d", id), "ok", msg)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.excursionData(c, id)
	if err != nil {
		return err
	}
	d.Assess = f
	return c.RenderInvalid("excursion", d.No(), d)
}

func (s *server) excursionDecide(c *web.Ctx) error {
	id, approve, reason, err := decision(c)
	if err != nil {
		return err
	}
	if err := s.svc.Decide(c.Actor(), id, approve, reason); err != nil {
		return err
	}
	msg := "Approved and closed."
	if !approve {
		msg = "Sent back."
	}
	return c.Redirect(path("/excursions/%d", id), "ok", msg)
}

// decision reads an approval form.
func decision(c *web.Ctx) (id int64, approve bool, reason string, err error) {
	if id, err = c.PathID(); err != nil {
		return
	}
	f := c.Form()
	approve = f.Choice("result", "Decision", []web.Option{{Value: "approve"}, {Value: "reject"}}, true) == "approve"
	reason = f.Text("reason", "Reason", 500, false)
	return id, approve, reason, formFault(f)
}

type reportPage struct {
	domain.Report
	F      *web.Form
	Causes []web.Point
	Counts []web.Point
	Export string
}

func (s *server) reportData(c *web.Ctx) (reportPage, error) {
	d := reportPage{F: filled(c, "from", "to"), Export: exportLink(c, "/reports/export.csv")}
	from, to := d.F.Date("from", "From", false), d.F.Date("to", "To", false)
	if to.IsZero() {
		y, m, day := time.Now().Date()
		to = time.Date(y, m, day, 0, 0, 0, 0, time.Local)
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, -29)
	}
	if to.Before(from) {
		d.F.Fail("to", "The end date is before the start date.")
	}
	d.F.Values.Set("from", web.FormatDate(from))
	d.F.Values.Set("to", web.FormatDate(to))
	var err error
	if d.Report, err = s.svc.Report(from, to); err != nil {
		return d, err
	}
	for name, n := range d.Report.Causes {
		d.Causes = append(d.Causes, web.Point{Label: name, Value: float64(n), Text: strconv.Itoa(n)})
	}
	sort.Slice(d.Causes, func(a, b int) bool {
		if d.Causes[a].Value != d.Causes[b].Value {
			return d.Causes[a].Value > d.Causes[b].Value
		}
		return d.Causes[a].Label < d.Causes[b].Label
	})
	for _, m := range d.Months {
		d.Counts = append(d.Counts, web.Point{Label: m.Name, Value: float64(m.Alerts + m.Actions), Text: fmt.Sprintf("%d, %d of them action", m.Alerts+m.Actions, m.Actions)})
	}
	return d, nil
}

func (s *server) reports(c *web.Ctx) error {
	d, err := s.reportData(c)
	if err != nil {
		return err
	}
	return c.Render("reports", "Reports", d)
}

func (s *server) reportExport(c *web.Ctx) error {
	d, err := s.reportData(c)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(d.Rows))
	for _, r := range d.Rows {
		rows = append(rows, []string{r.Room.Code, r.Point.Code, r.Point.Kind, r.Point.Unit(), rounded(r.Hours), rounded(r.Mean()), rounded(r.Min), rounded(r.Max), rounded(r.Alert), rounded(r.Action), rounded(r.Good()), strconv.Itoa(r.Alerts), strconv.Itoa(r.Actions)})
	}
	return c.CSV("environment.csv", []string{"room", "point", "kind", "unit", "controlled_hours", "mean", "lowest", "highest", "hours_alert", "hours_action", "within_action_percent", "excursions_alert", "excursions_action"}, rows)
}

func (s *server) settingsForm(c *web.Ctx) error {
	x, err := s.svc.Config()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", web.NewForm(map[string]string{"soon_days": whole(x.SoonDays), "keep_days": whole(x.KeepDays)}))
}

func (s *server) settingsSave(c *web.Ctx) error {
	f := c.Form()
	soon, keep := f.Int("soon_days", "Days ahead", 0, 365, true), f.Int("keep_days", "Days to keep", 14, 1100, true)
	if f.OK() {
		err := s.svc.SaveConfig(c.Actor(), soon, keep)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", f)
}
