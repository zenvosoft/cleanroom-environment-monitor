package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/audit"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/fault"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/store"
)

// ExcursionRow is an excursion with its point, its room and the lots that were
// in the room at that time.
type ExcursionRow struct {
	Excursion
	Point Point
	Room  Room
	Lots  []Lot
}

// During tells whether a lot was in the room between from and to.
func (l Lot) During(from, to time.Time) bool {
	return !l.From.After(to) && (l.To.IsZero() || !l.To.Before(from))
}

func (s *Service) excursionRows(tx *store.Tx, keep func(Excursion) bool) []ExcursionRow {
	var out []ExcursionRow
	for _, e := range s.excs.List(tx, keep) {
		x := ExcursionRow{Excursion: e}
		x.Point, _ = s.points.Get(tx, e.PointID) // points and rooms are never deleted
		x.Room, _ = s.rooms.Get(tx, e.RoomID)
		x.Lots = s.lots.List(tx, func(l Lot) bool { return l.RoomID == e.RoomID && l.During(e.From, e.Until()) })
		out = append(out, x)
	}
	sort.SliceStable(out, func(a, b int) bool {
		x, y := out[a], out[b]
		if (x.Status == Closed) != (y.Status == Closed) {
			return y.Status == Closed
		}
		if x.Level != y.Level && x.Status != Closed {
			return x.Level > y.Level
		}
		return x.ID > y.ID
	})
	return out
}

// Excursions returns excursions, the worst and latest first. status is empty for
// those that are not closed, or "all".
func (s *Service) Excursions(status, q string) ([]ExcursionRow, error) {
	var out []ExcursionRow
	q = strings.ToLower(q)
	err := s.db.View(func(tx *store.Tx) error {
		for _, x := range s.excursionRows(tx, func(e Excursion) bool {
			return status == "all" || status == "" && e.Status != Closed || e.Status == status
		}) {
			words := []string{x.No(), x.Point.Code, x.Room.Label(), x.CauseName(), x.Plan, x.Action}
			for _, l := range x.Lots {
				words = append(words, l.Code)
			}
			if strings.Contains(strings.ToLower(strings.Join(words, " ")), q) {
				out = append(out, x)
			}
		}
		return nil
	})
	return out, err
}

// ExcursionPage is an excursion with the readings around it.
type ExcursionPage struct {
	ExcursionRow
	Readings []Reading
	Limits   Limits
	From, To time.Time // of the readings
	History  []audit.Entry
}

// ExcursionByID returns one excursion.
func (s *Service) ExcursionByID(id int64) (ExcursionPage, error) {
	var p ExcursionPage
	err := s.db.View(func(tx *store.Tx) error {
		list := s.excursionRows(tx, func(e Excursion) bool { return e.ID == id })
		if len(list) == 0 {
			return store.ErrNotFound
		}
		p.ExcursionRow = list[0]
		around := max(p.Last.Sub(p.ExcursionRow.From)/2, 2*time.Hour)
		p.From, p.To = p.ExcursionRow.From.Add(-around), p.Last.Add(around)
		for _, r := range s.valid(tx, p.PointID) {
			if !r.At.Before(p.From) && !r.At.After(p.To) {
				p.Readings = append(p.Readings, r)
			}
		}
		h, err := s.historyOf(tx, p.RoomID)
		if err != nil {
			return err
		}
		p.Limits = p.Point.Limits(h.class, h.at(p.ExcursionRow.From))
		p.History = s.audit.For(tx, "excursion", id)
		return nil
	})
	return p, err
}

// Acknowledge records that somebody takes care of an excursion.
func (s *Service) Acknowledge(actor string, id int64, plan string) error {
	return s.db.Update(func(tx *store.Tx) error {
		e, err := s.excs.Get(tx, id)
		if err != nil {
			return err
		}
		if e.Status != Open && e.Status != Acknowledged {
			return fault.Invalid("", "%s has been assessed already.", e.No())
		}
		if e.Status == Open {
			e.AckBy, e.AckAt = actor, time.Now().UTC()
		}
		e.Status, e.Plan = Acknowledged, plan
		if err := s.excs.Update(tx, &e); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "acknowledged", "excursion", id, plan)
	})
}

// Assess records the cause, the impact on the lots and what was done. An
// excursion beyond the action limit then waits for a second person; one beyond
// the alert limit only is closed.
func (s *Service) Assess(actor string, id int64, cause, impact, reason, action string) (closed bool, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		e, err := s.excs.Get(tx, id)
		if err != nil {
			return err
		}
		if e.Status != Open && e.Status != Acknowledged {
			return fault.Invalid("", "%s has been assessed already.", e.No())
		}
		if nameOf(Causes, cause) == "" {
			return fault.Invalid("cause", "Choose a cause.")
		}
		if nameOf(Impacts, impact) == "" {
			return fault.Invalid("impact", "Choose the effect on products.")
		}
		if !e.Ended {
			for _, p := range s.pointRows(tx, func(p Point) bool { return p.ID == e.PointID && p.Active }) {
				if p.Seen && !p.Silent && p.Level > 0 {
					return fault.Invalid("", "%s is still beyond its limits: %s %s. Assess it when the value is back.", p.Code, text(p.Now.Value), p.Unit())
				}
			}
		}
		inside := s.lots.Count(tx, func(l Lot) bool { return l.RoomID == e.RoomID && l.During(e.From, e.Until()) })
		if impact == "empty" && inside > 0 {
			return fault.Invalid("impact", "There were lots in the room at that time: %d.", inside)
		}
		if (impact == "hold" || impact == "reject") && inside == 0 {
			return fault.Invalid("impact", "No lot is recorded for this time. Add the lot first, or choose another effect.")
		}
		e.Ended = true
		e.Cause, e.Impact, e.Text, e.Action, e.AssessBy, e.AssessAt = cause, impact, reason, action, actor, time.Now().UTC()
		e.Status = Assessed
		if closed = e.Level < 2; closed {
			e.Status = Closed
		}
		if err := s.excs.Update(tx, &e); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "assessed", "excursion", id, fmt.Sprintf("%s. %s: %s. Done: %s", e.CauseName(), e.ImpactName(), reason, action))
	})
	return closed, err
}

// Decide approves an assessment or sends it back. The person who assessed an
// excursion cannot approve it.
func (s *Service) Decide(actor string, id int64, approve bool, reason string) error {
	if !approve && reason == "" {
		return fault.Invalid("", "Enter what is missing in the assessment.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		e, err := s.excs.Get(tx, id)
		if err != nil {
			return err
		}
		if e.Status != Assessed {
			return fault.Invalid("", "%s does not wait for an approval.", e.No())
		}
		if e.AssessBy == actor {
			return fault.Invalid("", "A second person must check your assessment.")
		}
		action := "approved"
		if approve {
			e.Status, e.ApproveBy, e.ApproveAt = Closed, actor, time.Now().UTC()
			e.ReturnedBy, e.Returned = "", ""
		} else {
			action, e.Status, e.ReturnedBy, e.Returned = "sent back", Acknowledged, actor, reason
		}
		if err := s.excs.Update(tx, &e); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "excursion", id, reason)
	})
}

// StartLot records that a product is open in a room. A room that is not ready
// needs a reason by somebody who may override.
func (s *Service) StartLot(actor string, mayOverride bool, in Lot) (Lot, error) {
	if in.From.After(time.Now().Add(time.Minute)) {
		return in, fault.Invalid("from", "The time is in the future.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		rows := s.roomRows(tx, func(r Room) bool { return r.ID == in.RoomID && r.Active })
		if len(rows) == 0 {
			return fault.Invalid("room_id", "Choose a room.")
		}
		if _, dup := s.lots.First(tx, func(l Lot) bool {
			return l.RoomID == in.RoomID && strings.EqualFold(l.Code, in.Code) && (l.To.IsZero() || l.During(in.From, in.From))
		}); dup {
			return fault.Invalid("code", "Lot %s is in this room already.", in.Code)
		}
		if !rows[0].Ready() {
			why := strings.Join(rows[0].Missing, " ")
			if in.Override == "" {
				return fault.Invalid("override", "%s is not ready. %s", rows[0].Code, why)
			}
			if !mayOverride {
				return fault.Invalid("override", "Only the quality manager may start a lot in a room that is not ready. %s", why)
			}
		} else {
			in.Override = ""
		}
		in.By, in.From, in.To, in.EndBy = actor, in.From.UTC(), time.Time{}, ""
		if err := s.lots.Insert(tx, &in); err != nil {
			return err
		}
		detail := fmt.Sprintf("%s %s in %s", in.Code, in.Product, rows[0].Code)
		if in.Override != "" {
			detail += ", although not ready: " + in.Override
		}
		return s.audit.Add(tx, actor, "started", "lot", in.ID, detail)
	})
	return in, err
}

// EndLot records that a product has left the room.
func (s *Service) EndLot(actor string, id int64, to time.Time) error {
	if to.After(time.Now().Add(time.Minute)) {
		return fault.Invalid("", "The time is in the future.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		if !l.To.IsZero() {
			return fault.Invalid("", "Lot %s has left the room already.", l.Code)
		}
		if to.Before(l.From) {
			return fault.Invalid("", "The lot came into the room only on %s.", l.From.Local().Format(showLayout))
		}
		l.To, l.EndBy = to.UTC(), actor
		if err := s.lots.Update(tx, &l); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "ended", "lot", id, l.Code)
	})
}

// OpenLot finds a lot that is in a room now, by the codes of both.
func (s *Service) OpenLot(room, lot string) (int64, error) {
	var id int64
	err := s.db.View(func(tx *store.Tx) error {
		r, ok := s.rooms.First(tx, func(r Room) bool { return r.Code == code(room) })
		if !ok {
			return fault.Invalid("room", "There is no room %q.", room)
		}
		l, ok := s.lots.First(tx, func(l Lot) bool { return l.RoomID == r.ID && l.To.IsZero() && strings.EqualFold(l.Code, lot) })
		if !ok {
			return fault.Invalid("lot", "Lot %q is not in room %s.", lot, r.Code)
		}
		id = l.ID
		return nil
	})
	return id, err
}

// LotRow is a lot with its room.
type LotRow struct {
	Lot
	Room   Room
	Alerts int // excursions while it was in the room
	Action int // of these beyond the action limit
}

// Lots returns lots, the latest first.
func (s *Service) Lots(open bool, q string) ([]LotRow, error) {
	var out []LotRow
	q = strings.ToLower(q)
	err := s.db.View(func(tx *store.Tx) error {
		for _, l := range s.lots.List(tx, func(l Lot) bool { return !open || l.To.IsZero() }) {
			r, err := s.rooms.Get(tx, l.RoomID)
			if err != nil {
				return err
			}
			if !strings.Contains(strings.ToLower(l.Code+" "+l.Product+" "+r.Label()), q) {
				continue
			}
			x := LotRow{Lot: l, Room: r}
			for _, e := range s.excs.List(tx, func(e Excursion) bool { return e.RoomID == l.RoomID && l.During(e.From, e.Until()) }) {
				x.Alerts++
				if e.Level == 2 {
					x.Action++
				}
			}
			out = append(out, x)
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].From.After(out[b].From) })
	return out, err
}

// LotLine is what a point measured while a lot was in the room.
type LotLine struct {
	Point  Point
	N      int
	Min    float64
	Max    float64
	Mean   float64 // of the values
	Alert  int     // values beyond the alert limit only
	Action int     // values beyond the action limit
}

// LotPage is the record of the environment of a lot.
type LotPage struct {
	LotRow
	Lines   []LotLine
	Excs    []ExcursionRow
	Partial time.Time // readings before this time are gone, zero = all are there
	History []audit.Entry
}

// LotByID returns a lot with what was measured around it. The value that was valid
// when the lot came in counts too.
func (s *Service) LotByID(id int64) (LotPage, error) {
	var p LotPage
	err := s.db.View(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		p.Lot = l
		if p.Room, err = s.rooms.Get(tx, l.RoomID); err != nil {
			return err
		}
		h, err := s.historyOf(tx, l.RoomID)
		if err != nil {
			return err
		}
		to := l.To
		if to.IsZero() {
			to = time.Now()
		}
		if c := s.config(tx); c.PrunedTo.After(l.From) {
			p.Partial = c.PrunedTo
		}
		for _, x := range s.points.List(tx, func(x Point) bool { return x.RoomID == l.RoomID }) {
			line := LotLine{Point: x}
			sum := 0.0
			list := s.valid(tx, x.ID)
			for i, r := range list {
				last := r.At.Add(x.gap())
				if i+1 < len(list) && list[i+1].At.Before(last) {
					last = list[i+1].At
				}
				if r.At.After(to) || !last.After(l.From) {
					continue
				}
				if line.N == 0 {
					line.Min, line.Max = r.Value, r.Value
				}
				line.N++
				line.Min, line.Max = min(line.Min, r.Value), max(line.Max, r.Value)
				sum += r.Value
				when := r.At
				if when.Before(l.From) {
					when = l.From
				}
				switch level, _ := h.judge(x, when, r.Value); level {
				case 1:
					line.Alert++
				case 2:
					line.Action++
				}
			}
			if line.N > 0 {
				line.Mean = sum / float64(line.N)
			}
			if line.N > 0 || x.Active {
				p.Lines = append(p.Lines, line)
			}
		}
		p.Excs = s.excursionRows(tx, func(e Excursion) bool { return e.RoomID == l.RoomID && l.During(e.From, e.Until()) })
		p.History = s.audit.For(tx, "lot", id)
		return nil
	})
	return p, err
}

// NewTest begins a classification of a room with the limits of its class.
func (s *Service) NewTest(actor string, in Test) (int64, error) {
	if in.State != Operation && in.State != Rest {
		return 0, fault.Invalid("state", "Choose the state in which the room is tested.")
	}
	if in.At.After(time.Now().Add(time.Minute)) {
		return 0, fault.Invalid("at", "The time is in the future.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		r, err := s.rooms.Get(tx, in.RoomID)
		if err != nil || !r.Active {
			return fault.Invalid("room_id", "Choose a room.")
		}
		c, err := s.classes.Get(tx, r.ClassID)
		if err != nil {
			return err
		}
		in.Class, in.Limit05, in.Limit5, in.Need = c.Name, c.Limit(Fine, in.State), c.Limit(Coarse, in.State), r.Locations
		if in.Limit05 == 0 && in.Limit5 == 0 {
			return fault.Invalid("state", "Class %s has no particle limits for this state.", c.Name)
		}
		if in.CalDue.Before(startOfDay(in.At)) {
			return fault.Invalid("cal_due", "The calibration of the counter had expired on the day of the test.")
		}
		if least := in.MinLitres(); in.Litres < least-0.05 {
			return fault.Invalid("litres", "At least %s litres are needed for each sample, so that 20 particles would be found at the limit.", text(least))
		}
		in.At, in.By, in.Status = in.At.UTC(), actor, Draft
		if err := s.tests.Insert(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "started", "test", in.ID, fmt.Sprintf("%s, class %s %s", r.Code, c.Name, strings.ToLower(StateNames[in.State])))
	})
	return in.ID, err
}

func (s *Service) draft(tx *store.Tx, id int64) (Test, error) {
	t, err := s.tests.Get(tx, id)
	if err == nil && t.Status != Draft {
		err = fault.Invalid("", "%s has been submitted and can no longer be changed.", t.No())
	}
	return t, err
}

// AddSample adds a particle count to a draft. Several counts of one place are averaged.
func (s *Service) AddSample(actor string, in Sample) error {
	if in.Count5 > in.Count05 {
		return fault.Invalid("count_5", "There cannot be more particles of 5 µm than of 0.5 µm and larger.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.draft(tx, in.TestID); err != nil {
			return err
		}
		in.By = actor
		if err := s.samples.Insert(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "added sample", "test", in.TestID, fmt.Sprintf("%s: %s and %s", in.Place, text(in.Count05), text(in.Count5)))
	})
}

// DropSample removes a count that was entered wrongly from a draft.
func (s *Service) DropSample(actor string, id int64) (int64, error) {
	var x Sample
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if x, err = s.samples.Get(tx, id); err != nil {
			return err
		}
		if _, err := s.draft(tx, x.TestID); err != nil {
			return err
		}
		if err := s.samples.Delete(tx, id); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "removed sample", "test", x.TestID, fmt.Sprintf("%s: %s and %s", x.Place, text(x.Count05), text(x.Count5)))
	})
	return x.TestID, err
}

// Place is the result of one sampling location.
type Place struct {
	Name    string
	Samples []Sample
	Mean05  float64 // per m³
	Mean5   float64
	Pass    bool
}

// places averages the samples of each location. A location passes if both means
// are not above the limits:
//
//	particles per m³ = count ÷ litres × 1000
func (t Test) places(list []Sample) []Place {
	var out []Place
	find := map[string]int{}
	for _, x := range list {
		key := strings.ToLower(x.Place)
		i, ok := find[key]
		if !ok {
			i = len(out)
			find[key] = i
			out = append(out, Place{Name: x.Place})
		}
		out[i].Samples = append(out[i].Samples, x)
		out[i].Mean05 += x.Count05
		out[i].Mean5 += x.Count5
	}
	for i := range out {
		p := &out[i]
		n := float64(len(p.Samples)) * t.Litres / 1000
		p.Mean05, p.Mean5 = p.Mean05/n, p.Mean5/n
		p.Pass = (t.Limit05 == 0 || p.Mean05 <= t.Limit05) && (t.Limit5 == 0 || p.Mean5 <= t.Limit5)
	}
	return out
}

// Submit ends a draft and works out the result.
func (s *Service) Submit(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		t, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		places := t.places(s.samples.List(tx, func(x Sample) bool { return x.TestID == id }))
		if len(places) == 0 || int64(len(places)) < t.Need {
			return fault.Invalid("", "%d of %d locations have been sampled.", len(places), max(t.Need, 1))
		}
		t.Status, t.DoneBy, t.Pass = Submitted, actor, true
		for _, p := range places {
			t.Pass = t.Pass && p.Pass
		}
		if err := s.tests.Update(tx, &t); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "submitted", "test", id, map[bool]string{true: "passed", false: "not passed"}[t.Pass])
	})
}

// DecideTest approves or rejects a classification. It must be a second person.
func (s *Service) DecideTest(actor string, id int64, approve bool, reason string) error {
	if !approve && reason == "" {
		return fault.Invalid("", "Enter why the test is rejected.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		t, err := s.tests.Get(tx, id)
		if err != nil {
			return err
		}
		if t.Status != Submitted {
			return fault.Invalid("", "%s does not wait for an approval.", t.No())
		}
		if t.DoneBy == actor {
			return fault.Invalid("", "A second person must check your test.")
		}
		action := "approved"
		t.Status, t.ApproveBy, t.ApproveAt, t.Reason = Approved, actor, time.Now().UTC(), reason
		if !approve {
			action, t.Status = "rejected", Rejected
		}
		if err := s.tests.Update(tx, &t); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "test", id, reason)
	})
}

// TestRow is a classification with its room.
type TestRow struct {
	Test
	Room Room
}

// Tests returns all classifications, the latest first.
func (s *Service) Tests(q string) ([]TestRow, error) {
	var out []TestRow
	q = strings.ToLower(q)
	err := s.db.View(func(tx *store.Tx) error {
		for _, t := range s.tests.List(tx, nil) {
			r, err := s.rooms.Get(tx, t.RoomID)
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(t.No()+" "+r.Label()+" "+t.Class+" "+t.Counter), q) {
				out = append(out, TestRow{t, r})
			}
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].At.After(out[b].At) })
	return out, err
}

// TestPage is a classification with its results.
type TestPage struct {
	TestRow
	Places  []Place
	History []audit.Entry
}

// TestByID returns one classification.
func (s *Service) TestByID(id int64) (TestPage, error) {
	var p TestPage
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if p.Test, err = s.tests.Get(tx, id); err != nil {
			return err
		}
		p.Places = p.places(s.samples.List(tx, func(x Sample) bool { return x.TestID == id }))
		p.History = s.audit.For(tx, "test", id)
		p.Room, err = s.rooms.Get(tx, p.RoomID)
		return err
	})
	return p, err
}

// ReportRow is a point in a period.
type ReportRow struct {
	Point   Point
	Room    Room
	Hours   float64
	Alert   float64
	Action  float64
	Sum     float64
	Values  int64
	Min     float64
	Max     float64
	Alerts  int // excursions beyond the alert limit only
	Actions int
}

// Mean is the average over time, or 0 without any hours.
func (r ReportRow) Mean() float64 { return share(r.Sum, r.Hours) }

// Good is the share of the controlled time within the action limits, in percent.
func (r ReportRow) Good() float64 { return share(100*(r.Hours-r.Action), r.Hours) }

// Beyond is the share beyond the alert limit, action limit included.
func (r ReportRow) Beyond() float64 { return share(100*(r.Alert+r.Action), r.Hours) }

func share(a, b float64) float64 {
	if b <= 0 {
		return 0
	}
	return a / b
}

// Report covers the days from and to, both included.
type Report struct {
	Rows    []ReportRow
	Causes  map[string]int // excursions by cause, for the closed and assessed ones
	Alerts  int
	Actions int
	Waiting int           // not closed yet
	Assess  time.Duration // average time from the end to the assessment
	Months  []Month
}

// Month counts excursions by the month in which they began.
type Month struct {
	Name    string
	Alerts  int
	Actions int
}

// Report adds up a period by point.
func (s *Service) Report(from, to time.Time) (Report, error) {
	out := Report{Causes: map[string]int{}}
	first, last := from.Format(dayLayout), to.Format(dayLayout)
	err := s.db.View(func(tx *store.Tx) error {
		rows := map[int64]*ReportRow{}
		for _, d := range s.days.List(tx, func(d Day) bool { return d.Day >= first && d.Day <= last }) {
			r := rows[d.PointID]
			if r == nil {
				r = &ReportRow{Min: d.Min, Max: d.Max}
				rows[d.PointID] = r
			}
			r.Hours += d.Hours
			r.Alert += d.Alert
			r.Action += d.Action
			r.Sum += d.Sum
			r.Values += d.Count
			r.Min, r.Max = min(r.Min, d.Min), max(r.Max, d.Max)
		}
		months := map[string]*Month{}
		assessed, wait := 0, time.Duration(0)
		for _, e := range s.excs.List(tx, func(e Excursion) bool {
			d := e.From.Local().Format(dayLayout)
			return d >= first && d <= last
		}) {
			r := rows[e.PointID]
			if r == nil {
				r = &ReportRow{}
				rows[e.PointID] = r
			}
			name := e.From.Local().Format("2006-01")
			if months[name] == nil {
				months[name] = &Month{Name: name}
			}
			if e.Level == 2 {
				r.Actions++
				out.Actions++
				months[name].Actions++
			} else {
				r.Alerts++
				out.Alerts++
				months[name].Alerts++
			}
			if e.Status != Closed {
				out.Waiting++
			}
			if e.Cause != "" {
				out.Causes[e.CauseName()]++
				assessed++
				wait += max(e.AssessAt.Sub(e.Last), 0)
			}
		}
		if assessed > 0 {
			out.Assess = wait / time.Duration(assessed)
		}
		for _, m := range months {
			out.Months = append(out.Months, *m)
		}
		for _, p := range s.pointRows(tx, nil) {
			r := rows[p.ID]
			if r == nil {
				if !p.Active {
					continue
				}
				r = &ReportRow{}
			}
			r.Point, r.Room = p.Point, p.Room
			out.Rows = append(out.Rows, *r)
		}
		return nil
	})
	sort.Slice(out.Months, func(a, b int) bool { return out.Months[a].Name < out.Months[b].Name })
	return out, err
}
