package handlers

import (
	"strconv"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/domain"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/auth"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/web"
)

func (s *server) lotList(c *web.Ctx) error {
	f := filled(c, "q", "inside")
	list, err := s.svc.Lots(f.Bool("inside"), f.Get("q"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("lots", "Lots", struct {
		F      *web.Form
		Rows   []domain.LotRow
		Pager  web.Pager
		Export string
	}{f, rows, pager, exportLink(c, "/lots/export.csv")})
}

func (s *server) lotExport(c *web.Ctx) error {
	list, err := s.svc.Lots(c.Query("inside") == "on", c.Query("q"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, l := range list {
		rows = append(rows, []string{l.Code, l.Product, l.Room.Code, stamp(l.From), stamp(l.To), l.By, l.EndBy, l.Override, strconv.Itoa(l.Alerts), strconv.Itoa(l.Action)})
	}
	return c.CSV("lots.csv", []string{"lot", "product", "room", "from", "to", "started_by", "ended_by", "started_although_not_ready", "excursions", "excursions_action"}, rows)
}

type lotForm struct {
	F     *web.Form
	Rooms []domain.RoomRow
	Pick  []web.Option
}

func (s *server) lotData(f *web.Form) (lotForm, error) {
	d := lotForm{F: f}
	rooms, err := s.svc.Rooms()
	for _, r := range rooms {
		if !r.Active {
			continue
		}
		d.Rooms = append(d.Rooms, r)
		label := r.Label()
		if !r.Ready() {
			label += " (not ready)"
		}
		d.Pick = append(d.Pick, web.Option{Value: whole(r.ID), Label: label})
	}
	return d, err
}

func (s *server) lotNew(c *web.Ctx) error {
	d, err := s.lotData(web.NewForm(map[string]string{"room_id": c.Query("room"), "from": web.FormatDateTime(time.Now())}))
	if err != nil {
		return err
	}
	return c.Render("lot_form", "Start a lot", d)
}

func (s *server) lotSave(c *web.Ctx) error {
	f := c.Form()
	l := domain.Lot{RoomID: f.ID("room_id", "Room", true), Code: f.Text("code", "Lot", 60, true), Product: f.Text("product", "Product", 100, false),
		From: f.DateTime("from", "Time", true), Override: f.Text("override", "Reason", 300, false)}
	if f.OK() {
		saved, err := s.svc.StartLot(c.Actor(), c.User.Can(auth.Supervisor), l)
		if err == nil {
			return c.Redirect(path("/lots/%d", saved.ID), "ok", "The lot is in the room.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.lotData(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("lot_form", "Start a lot", d)
}

func (s *server) lotView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.LotByID(id)
	if err != nil {
		return err
	}
	return c.Render("lot", "Lot "+p.Code, struct {
		domain.LotPage
		F *web.Form
	}{p, web.NewForm(map[string]string{"to": web.FormatDateTime(time.Now())})})
}

func (s *server) lotEnd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	to := f.DateTime("to", "Time", true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.EndLot(c.Actor(), id, to); err != nil {
		return err
	}
	return c.Redirect(path("/lots/%d", id), "ok", "The lot has left the room.")
}

func (s *server) testList(c *web.Ctx) error {
	list, err := s.svc.Tests(c.Query("q"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("tests", "Classification", struct {
		F      *web.Form
		Rows   []domain.TestRow
		Pager  web.Pager
		Export string
	}{filled(c, "q"), rows, pager, exportLink(c, "/tests/export.csv")})
}

func (s *server) testExport(c *web.Ctx) error {
	list, err := s.svc.Tests(c.Query("q"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, t := range list {
		result := ""
		if t.Status != domain.Draft {
			result = map[bool]string{true: "passed", false: "not passed"}[t.Pass]
		}
		rows = append(rows, []string{t.No(), t.Room.Code, stamp(t.At), t.State, t.Class, optional(t.Limit05), optional(t.Limit5), rounded(t.Litres), t.Counter, web.FormatDate(t.CalDue), t.Status, result, t.DoneBy, t.ApproveBy, stamp(t.ApproveAt), t.Reason})
	}
	return c.CSV("classifications.csv", []string{"test", "room", "at", "state", "class", "limit_05", "limit_5", "litres", "counter", "calibration_due", "status", "result", "submitted_by", "decided_by", "decided_at", "reason"}, rows)
}

type testForm struct {
	F      *web.Form
	Rooms  []web.Option
	States []web.Option
}

func (s *server) testData(f *web.Form) (testForm, error) {
	d := testForm{F: f, States: stateOptions()[:2]}
	rooms, err := s.svc.Rooms()
	for _, r := range rooms {
		if r.Active {
			d.Rooms = append(d.Rooms, web.Option{Value: whole(r.ID), Label: r.Label() + ", " + r.Class.Name})
		}
	}
	return d, err
}

func (s *server) testNew(c *web.Ctx) error {
	d, err := s.testData(web.NewForm(map[string]string{"room_id": c.Query("room"), "at": web.FormatDateTime(time.Now()), "state": domain.Rest}))
	if err != nil {
		return err
	}
	return c.Render("test_form", "New classification", d)
}

func (s *server) testSave(c *web.Ctx) error {
	f := c.Form()
	d, err := s.testData(f)
	if err != nil {
		return err
	}
	t := domain.Test{RoomID: f.ID("room_id", "Room", true), At: f.DateTime("at", "Time", true), State: f.Choice("state", "State", d.States, true), Litres: f.Float("litres", "Volume", 0.1, 100000, true),
		Counter: f.Text("counter", "Particle counter", 100, true), CalDue: f.Date("cal_due", "Calibration", true), Note: f.Text("note", "Note", 500, false)}
	if f.OK() {
		id, err := s.svc.NewTest(c.Actor(), t)
		if err == nil {
			return c.Redirect(path("/tests/%d", id), "ok", "Now enter the counts.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("test_form", "New classification", d)
}

type testPage struct {
	domain.TestPage
	F    *web.Form
	Mine bool
}

func (s *server) testPage(c *web.Ctx, id int64, f *web.Form) (testPage, error) {
	p, err := s.svc.TestByID(id)
	return testPage{p, f, p.DoneBy == c.Actor()}, err
}

func (s *server) testView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.testPage(c, id, web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("test", d.No(), d)
}

func (s *server) sampleAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Sample{TestID: id, Place: f.Text("place", "Location", 60, true), Count05: f.Float("count_05", "Particles", 0, 1e9, true), Count5: f.Float("count_5", "Particles", 0, 1e9, false)}
	if f.OK() {
		err := s.svc.AddSample(c.Actor(), x)
		if err == nil {
			return c.Redirect(path("/tests/%d", id), "ok", "Count added.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.testPage(c, id, f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("test", d.No(), d)
}

func (s *server) sampleDrop(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	test, err := s.svc.DropSample(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(path("/tests/%d", test), "ok", "Count removed.")
}

func (s *server) testSubmit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := s.svc.Submit(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect(path("/tests/%d", id), "ok", "Submitted. A quality manager must approve it now.")
}

func (s *server) testDecide(c *web.Ctx) error {
	id, approve, reason, err := decision(c)
	if err != nil {
		return err
	}
	if err := s.svc.DecideTest(c.Actor(), id, approve, reason); err != nil {
		return err
	}
	msg := "Approved."
	if !approve {
		msg = "Rejected. It does not count for the room."
	}
	return c.Redirect(path("/tests/%d", id), "ok", msg)
}
