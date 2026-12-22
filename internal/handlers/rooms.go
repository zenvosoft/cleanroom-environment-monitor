package handlers

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/domain"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/web"
)

func (s *server) classList(c *web.Ctx) error {
	list, err := s.svc.Classes()
	if err != nil {
		return err
	}
	return c.Render("classes", "Classes", list)
}

type classForm struct {
	recordForm
	Iso     string
	History any
}

func classData(f *web.Form, id int64) classForm {
	d := classForm{recordForm: recordForm{f, id == 0, "Add class", "/classes/new", "/classes"}}
	if id != 0 {
		d.Title, d.Action = "Edit class", path("/classes/%d/edit", id)
	}
	return d
}

// classNew can fill in the limits of an ISO class from the formula.
func (s *server) classNew(c *web.Ctx) error {
	v := map[string]string{"alert_pc": "50"}
	d := classData(nil, 0)
	if n, err := strconv.ParseFloat(c.Query("iso"), 64); err == nil && n >= 1 && n <= 9 {
		d.Iso = c.Query("iso")
		fine, coarse := domain.ISOLimit(n, 0.5), domain.ISOLimit(n, 5)
		v["name"], v["source"] = "ISO "+web.FormatFloat(n), "Formula of ISO 14644-1"
		v["rest_05"], v["oper_05"], v["rest_5"], v["oper_5"] = optional(fine), optional(fine), optional(coarse), optional(coarse)
	}
	d.F = web.NewForm(v)
	return c.Render("class_form", d.Title, d)
}

func (s *server) classEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, h, err := s.svc.ClassByID(id)
	if err != nil {
		return err
	}
	d := classData(web.NewForm(map[string]string{
		"name": x.Name, "rest_05": optional(x.Rest05), "rest_5": optional(x.Rest5), "oper_05": optional(x.Oper05), "oper_5": optional(x.Oper5),
		"alert_pc": optional(x.AlertPc), "source": x.Source, "active": web.Checked(x.Active),
	}), id)
	d.History = h
	return c.Render("class_form", d.Title, d)
}

func (s *server) classSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Class{
		Name: f.Text("name", "Name", 60, true), Rest05: f.Float("rest_05", "Limit", 0, 1e10, false), Rest5: f.Float("rest_5", "Limit", 0, 1e10, false),
		Oper05: f.Float("oper_05", "Limit", 0, 1e10, false), Oper5: f.Float("oper_5", "Limit", 0, 1e10, false),
		AlertPc: f.Float("alert_pc", "Alert limit", 0, 99, false), Source: f.Text("source", "Source", 200, true), Active: f.Bool("active"),
	}
	reason := f.Text("reason", "Reason", 300, false)
	if f.OK() {
		_, err := s.svc.SaveClass(c.Actor(), id, x, reason)
		if err == nil {
			return c.Redirect("/classes", "ok", "Class saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := classData(f, id)
	if id != 0 {
		_, h, err := s.svc.ClassByID(id)
		if err != nil {
			return err
		}
		d.History = h
	}
	return c.RenderInvalid("class_form", d.Title, d)
}

var roomFilters = []web.Option{{Value: "ready", Label: "Ready"}, {Value: "beyond", Label: "Beyond a limit"}, {Value: "shut", Label: "Shut down"}, {Value: "unused", Label: "Not in use"}}

func (s *server) roomList(c *web.Ctx) error {
	list, err := s.svc.Rooms()
	if err != nil {
		return err
	}
	f := filled(c, "q", "state")
	var rows []domain.RoomRow
	for _, r := range list {
		keep := r.Active
		switch f.Get("state") {
		case "ready":
			keep = r.Active && r.Ready()
		case "beyond":
			keep = r.Status() == "Action limit" || r.Status() == "Alert limit"
		case "shut":
			keep = r.Active && r.State == domain.Shut
		case "unused":
			keep = !r.Active
		}
		if keep && contains(r.Label()+" "+r.Class.Name, f.Get("q")) {
			rows = append(rows, r)
		}
	}
	page, pager := web.Paginate(c, rows, 50)
	return c.Render("rooms", "Rooms", struct {
		F       *web.Form
		Filters []web.Option
		Rows    []domain.RoomRow
		Pager   web.Pager
	}{f, roomFilters, page, pager})
}

type roomForm struct {
	recordForm
	Classes []web.Option
	States  []web.Option
}

func (s *server) roomData(f *web.Form, id int64) (roomForm, error) {
	d := roomForm{recordForm: recordForm{f, id == 0, "Add room", "/rooms/new", "/rooms"}, States: stateOptions()}
	if id != 0 {
		d.Title, d.Action, d.Back = "Edit room", path("/rooms/%d/edit", id), path("/rooms/%d", id)
	}
	list, err := s.svc.Classes()
	for _, x := range list {
		if x.Active || whole(x.ID) == f.Get("class_id") {
			d.Classes = append(d.Classes, web.Option{Value: whole(x.ID), Label: x.Name})
		}
	}
	return d, err
}

func (s *server) roomNew(c *web.Ctx) error {
	d, err := s.roomData(web.NewForm(map[string]string{"state": domain.Operation, "months": "12"}), 0)
	if err != nil {
		return err
	}
	return c.Render("room_form", d.Title, d)
}

func (s *server) roomEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, err := s.svc.RoomPage(id)
	if err != nil {
		return err
	}
	d, err := s.roomData(web.NewForm(map[string]string{
		"code": r.Code, "name": r.Name, "class_id": whole(r.ClassID), "area": optional(r.Area), "locations": whole(r.Locations), "months": whole(r.Months), "active": web.Checked(r.Active),
	}), id)
	if err != nil {
		return err
	}
	return c.Render("room_form", d.Title, d)
}

func (s *server) roomSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	d, err := s.roomData(f, id)
	if err != nil {
		return err
	}
	r := domain.Room{
		Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 100, true), ClassID: f.ID("class_id", "Class", true), Area: f.Float("area", "Area", 0, 100000, false),
		Locations: f.Int("locations", "Locations", 1, 500, true), Months: f.Int("months", "Months", 0, 60, false), State: f.Text("state", "State", 20, id == 0), Active: f.Bool("active"),
	}
	if f.OK() {
		saved, err := s.svc.SaveRoom(c.Actor(), id, r)
		if err == nil {
			return c.Redirect(path("/rooms/%d", saved), "ok", "Room saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("room_form", d.Title, d)
}

type roomPage struct {
	domain.RoomPage
	F      *web.Form
	States []web.Option
}

func (s *server) roomView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.RoomPage(id)
	if err != nil {
		return err
	}
	d := roomPage{RoomPage: p, F: web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now())})}
	for _, o := range stateOptions() {
		if o.Value != p.State {
			d.States = append(d.States, o)
		}
	}
	return c.Render("room", p.Code, d)
}

func (s *server) roomState(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	state, at, reason := f.Choice("state", "State", stateOptions(), true), f.DateTime("at", "Time", true), f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.SetState(c.Actor(), id, state, at, reason); err != nil {
		return err
	}
	return c.Redirect(path("/rooms/%d", id), "ok", "State changed.")
}

func kindOptions() []web.Option {
	out := make([]web.Option, 0, len(domain.Kinds))
	for _, k := range domain.Kinds {
		out = append(out, web.Option{Value: k, Label: domain.KindNames[k]})
	}
	return out
}

func (s *server) pointList(c *web.Ctx) error {
	list, err := s.svc.Points()
	if err != nil {
		return err
	}
	f := filled(c, "q", "kind", "unused")
	var rows []domain.PointRow
	for _, p := range list {
		if p.Active != f.Bool("unused") && (f.Get("kind") == "" || p.Kind == f.Get("kind")) && contains(p.Code+" "+p.Place+" "+p.Sensor+" "+p.Room.Label(), f.Get("q")) {
			rows = append(rows, p)
		}
	}
	page, pager := web.Paginate(c, rows, 50)
	return c.Render("points", "Measuring points", struct {
		F     *web.Form
		Kinds []web.Option
		Rows  []domain.PointRow
		Pager web.Pager
	}{f, kindOptions(), page, pager})
}

type pointForm struct {
	recordForm
	Rooms []web.Option
	Kinds []web.Option
}

func (s *server) pointData(f *web.Form, id int64) (pointForm, error) {
	d := pointForm{recordForm: recordForm{f, id == 0, "Add measuring point", "/points/new", "/points"}, Kinds: kindOptions()}
	if id != 0 {
		d.Title, d.Action, d.Back = "Edit measuring point", path("/points/%d/edit", id), path("/points/%d", id)
	}
	rooms, err := s.svc.Rooms()
	for _, r := range rooms {
		if v := whole(r.ID); r.Active || v == f.Get("room_id") || v == f.Get("against") {
			d.Rooms = append(d.Rooms, web.Option{Value: v, Label: r.Label()})
		}
	}
	return d, err
}

func (s *server) pointNew(c *web.Ctx) error {
	d, err := s.pointData(web.NewForm(map[string]string{"room_id": c.Query("room"), "delay": "5", "gap": "15"}), 0)
	if err != nil {
		return err
	}
	return c.Render("point_form", d.Title, d)
}

func (s *server) pointEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, _, err := s.svc.Readings(id)
	if err != nil {
		return err
	}
	d, err := s.pointData(web.NewForm(map[string]string{
		"code": p.Code, "room_id": whole(p.RoomID), "kind": p.Kind, "place": p.Place, "against": web.IDString(p.Against),
		"action_low": limit(p.ActionLow), "alert_low": limit(p.AlertLow), "alert_high": limit(p.AlertHigh), "action_high": limit(p.ActionHigh),
		"delay": whole(p.Delay), "gap": whole(p.Gap), "sensor": p.Sensor, "cal_due": web.FormatDate(p.CalDue), "active": web.Checked(p.Active),
	}), id)
	if err != nil {
		return err
	}
	return c.Render("point_form", d.Title, d)
}

// measured reads an optional number; an empty field has no value.
func measured(f *web.Form, name, label string, min, max float64) *float64 {
	if f.Get(name) == "" {
		return nil
	}
	v := f.Float(name, label, min, max, true)
	return &v
}

func (s *server) pointSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	d, err := s.pointData(f, id)
	if err != nil {
		return err
	}
	p := domain.Point{
		Code: f.Text("code", "Code", 30, true), RoomID: f.ID("room_id", "Room", true), Kind: f.Choice("kind", "Measures", d.Kinds, true), Place: f.Text("place", "Place", 100, false), Against: f.ID("against", "Other side", false),
		ActionLow: measured(f, "action_low", "Lower action limit", -2000, 2000), AlertLow: measured(f, "alert_low", "Lower alert limit", -2000, 2000),
		AlertHigh: measured(f, "alert_high", "Upper alert limit", -2000, 2000), ActionHigh: measured(f, "action_high", "Upper action limit", -2000, 2000),
		Delay: f.Int("delay", "Minutes", 0, 1440, false), Gap: f.Int("gap", "Minutes", 1, 44640, true), Sensor: f.Text("sensor", "Sensor", 100, false), CalDue: f.Date("cal_due", "Calibration due", false), Active: f.Bool("active"),
	}
	reason := f.Text("reason", "Reason", 300, false)
	if f.OK() {
		saved, err := s.svc.SavePoint(c.Actor(), id, p, reason)
		if err == nil {
			return c.Redirect(path("/points/%d", saved), "ok", "Measuring point saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("point_form", d.Title, d)
}

var ranges = []web.Option{{Value: "1", Label: "1 day"}, {Value: "3", Label: "3 days"}, {Value: "7", Label: "7 days"}, {Value: "30", Label: "30 days"}, {Value: "90", Label: "90 days"}}

func (s *server) pointView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f, days := filled(c, "days"), 3
	for _, o := range ranges {
		if o.Value == f.Get("days") {
			days, _ = strconv.Atoi(o.Value) // the options are numbers
		}
	}
	f.Values.Set("days", strconv.Itoa(days))
	to := time.Now()
	from := to.AddDate(0, 0, -days)
	p, err := s.svc.PointPage(id, from)
	if err != nil {
		return err
	}
	p.Days = p.Days[:min(len(p.Days), 14)]
	return c.Render("point", p.Code, struct {
		domain.PointPage
		F      *web.Form
		Ranges []web.Option
		Chart  chart
		From   time.Time
		To     time.Time
	}{p, f, ranges, draw(from, to, time.Duration(p.Gap)*time.Minute, p.Limits, p.Readings), from, to})
}

// chart is an SVG drawing in a box of 1000 by 200.
type chart struct {
	Line   string
	Alert  []float64 // heights of the limits
	Action []float64
	Low    float64
	Top    float64
	Any    bool
}

// draw joins the values with a line that breaks where data are missing. The scale
// covers the values and the limits near them.
func draw(from, to time.Time, gap time.Duration, l domain.Limits, list []domain.Reading) chart {
	var c chart
	if len(list) == 0 || !to.After(from) {
		return c
	}
	c.Any, c.Low, c.Top = true, list[0].Value, list[0].Value
	for _, r := range list {
		c.Low, c.Top = min(c.Low, r.Value), max(c.Top, r.Value)
	}
	size := max(c.Top-c.Low, math.Abs(c.Top), 1)
	low, top := c.Low, c.Top
	for _, v := range []*float64{l.ActionLow, l.AlertLow, l.AlertHigh, l.ActionHigh} {
		if v != nil && *v > low-2*size && *v < top+2*size {
			c.Low, c.Top = min(c.Low, *v), max(c.Top, *v)
		}
	}
	step := math.Pow(10, math.Floor(math.Log10(max(c.Top-c.Low, 1)))) / 2
	low = c.Low
	c.Low, c.Top = math.Floor(c.Low/step-0.2)*step, math.Ceil(c.Top/step+0.2)*step
	if low >= 0 {
		c.Low = max(c.Low, 0)
	}
	y := func(v float64) float64 { return math.Round((1-(v-c.Low)/(c.Top-c.Low))*2000) / 10 }
	for _, v := range []*float64{l.AlertLow, l.AlertHigh} {
		if v != nil && *v >= c.Low && *v <= c.Top {
			c.Alert = append(c.Alert, y(*v))
		}
	}
	for _, v := range []*float64{l.ActionLow, l.ActionHigh} {
		if v != nil && *v >= c.Low && *v <= c.Top {
			c.Action = append(c.Action, y(*v))
		}
	}
	var b strings.Builder
	last := time.Time{}
	for _, r := range list {
		x := min(max(r.At.Sub(from).Seconds()/to.Sub(from).Seconds(), 0), 1) * 1000
		pen := "L"
		if last.IsZero() || r.At.Sub(last) > gap {
			pen = "M"
		}
		fmt.Fprintf(&b, "%s%.1f %.1f", pen, x, y(r.Value))
		if pen == "M" {
			b.WriteString("h.1") // a single value is visible too
		}
		last = r.At
	}
	c.Line = b.String()
	return c
}

func (s *server) pointDays(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.PointPage(id, time.Now())
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(p.Days))
	for _, d := range p.Days {
		mean := ""
		if d.Hours > 0 {
			mean = rounded(d.Sum / d.Hours)
		}
		rows = append(rows, []string{p.Code, d.Day, rounded(d.Hours), mean, rounded(d.Min), rounded(d.Max), rounded(d.Alert), rounded(d.Action), p.Unit()})
	}
	return c.CSV(p.Code+"-days.csv", []string{"point", "day", "controlled_hours", "mean", "lowest", "highest", "hours_alert", "hours_action", "unit"}, rows)
}

type readingPage struct {
	Point domain.Point
	Rows  []domain.Reading
	Pager web.Pager
	F     *web.Form
	Drop  *web.Form
}

func (s *server) readingPage(c *web.Ctx, id int64, f *web.Form) (readingPage, error) {
	p, list, err := s.svc.Readings(id)
	rows, pager := web.Paginate(c, list, 100)
	return readingPage{p, rows, pager, f, web.NewForm(nil)}, err
}

func (s *server) readingList(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.readingPage(c, id, web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now())}))
	if err != nil {
		return err
	}
	return c.Render("readings", "Readings of "+d.Point.Code, d)
}

func (s *server) readingAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	d, err := s.readingPage(c, id, f)
	if err != nil {
		return err
	}
	in := domain.Input{Point: d.Point.Code, Value: measured(f, "value", "Value", -1e4, 1e12), Count: measured(f, "count", "Particles", 0, 1e12),
		Reading: domain.Reading{At: f.DateTime("at", "Time", true), Litres: f.Float("litres", "Volume", 0, 100000, false), Note: f.Text("note", "Note", 300, false), By: c.Actor()}}
	if f.OK() {
		out, err := s.svc.AddReadings(c.Actor(), "by hand, "+in.At.Local().Format("2 Jan 2006 15:04"), []domain.Input{in})
		if err == nil {
			return c.Redirect(path("/points/%d", id), "ok", storedText(out))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("readings", "Readings of "+d.Point.Code, d)
}

func (s *server) readingReject(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	from, to, reason := f.DateTime("from", "From", true), f.DateTime("to", "To", true), f.Text("reason", "Reason", 200, true)
	if err := formFault(f); err != nil {
		return err
	}
	n, err := s.svc.Reject(c.Actor(), id, from, to, reason)
	if err != nil {
		return err
	}
	return c.Redirect(path("/points/%d/readings", id), "ok", fmt.Sprintf("Readings that no longer count: %d.", n))
}

func (s *server) readingExport(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, list, err := s.svc.Readings(id)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		count := ""
		if r.Litres > 0 {
			count = rounded(r.Count)
		}
		rows = append(rows, []string{p.Code, stamp(r.At), rounded(r.Value), count, optional(r.Litres), r.By, r.Note, r.Bad})
	}
	return c.CSV(p.Code+"-readings.csv", []string{"point", "at", "value", "count", "litres", "by", "note", "declared_wrong"}, rows)
}

func storedText(out domain.Stored) string {
	text := fmt.Sprintf("%d readings stored.", out.Stored)
	if out.Stored == 1 {
		text = "1 reading stored."
	}
	if out.Repeated > 0 {
		text += fmt.Sprintf(" %d were there already.", out.Repeated)
	}
	if len(out.Excursions) > 0 {
		text += " Excursions: " + strings.Join(out.Excursions, ", ") + "."
	}
	return text
}
