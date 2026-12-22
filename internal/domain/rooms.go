package domain

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/audit"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/fault"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/store"
)

var codePattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_.-]*$`)

func code(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func (s *Service) config(tx *store.Tx) Settings {
	if c, ok := s.settings.First(tx, nil); ok {
		return c
	}
	return Settings{SoonDays: 30, KeepDays: 90}
}

func (s *Service) putConfig(tx *store.Tx, c *Settings) error {
	if c.ID == 0 {
		return s.settings.Insert(tx, c)
	}
	return s.settings.Update(tx, c)
}

// Config returns the settings.
func (s *Service) Config() (Settings, error) {
	var c Settings
	err := s.db.View(func(tx *store.Tx) error { c = s.config(tx); return nil })
	return c, err
}

// SaveConfig changes the settings.
func (s *Service) SaveConfig(actor string, soon, keep int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		c := s.config(tx)
		c.SoonDays, c.KeepDays = soon, keep
		if err := s.putConfig(tx, &c); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "settings", c.ID, fmt.Sprintf("announce %d days ahead, keep readings %d days", soon, keep))
	})
}

// Classes returns all classes by name.
func (s *Service) Classes() ([]Class, error) {
	var out []Class
	err := s.db.View(func(tx *store.Tx) error { out = s.classes.List(tx, nil); return nil })
	sort.SliceStable(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out, err
}

// ClassByID returns one class with its history.
func (s *Service) ClassByID(id int64) (Class, []audit.Entry, error) {
	var c Class
	var h []audit.Entry
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		c, err = s.classes.Get(tx, id)
		h = s.audit.For(tx, "class", id)
		return err
	})
	return c, h, err
}

// SaveClass adds a class (id 0) or changes one.
func (s *Service) SaveClass(actor string, id int64, in Class, reason string) (int64, error) {
	if in.Rest05 == 0 && in.Rest5 == 0 && in.Oper05 == 0 && in.Oper5 == 0 {
		return 0, fault.Invalid("rest_05", "Enter at least one limit.")
	}
	if in.Rest5 > in.Rest05 && in.Rest05 > 0 || in.Oper5 > in.Oper05 && in.Oper05 > 0 {
		return 0, fault.Invalid("rest_5", "There cannot be more particles of 5 µm than of 0.5 µm and larger.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.classes.First(tx, func(c Class) bool { return strings.EqualFold(c.Name, in.Name) && c.ID != id }); dup {
			return fault.Invalid("name", "There is a class with this name already.")
		}
		detail := fmt.Sprintf("%s: at rest %s and %s, in operation %s and %s per m³, alert at %g %%, source %s", in.Name, text(in.Rest05), text(in.Rest5), text(in.Oper05), text(in.Oper5), in.AlertPc, in.Source)
		if id == 0 {
			in.Active = true
			if err := s.classes.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "created", "class", id, detail)
		}
		old, err := s.classes.Get(tx, id)
		if err != nil {
			return err
		}
		if reason == "" {
			return fault.Invalid("reason", "Enter why the limits are changed.")
		}
		if r, used := s.rooms.First(tx, func(r Room) bool { return r.ClassID == id && r.Active }); used && !in.Active {
			return fault.Invalid("active", "Room %s still has this class.", r.Code)
		}
		in.Meta = old.Meta
		if err := s.classes.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "class", id, reason+". Now "+detail)
	})
	return id, err
}

// SaveRoom adds a room (id 0) or changes one. A new room begins in the state in.State.
func (s *Service) SaveRoom(actor string, id int64, in Room) (int64, error) {
	in.Code = code(in.Code)
	if !codePattern.MatchString(in.Code) {
		return 0, fault.Invalid("code", "Use letters, digits, dots, hyphens and underscores only.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.rooms.First(tx, func(r Room) bool { return r.Code == in.Code && r.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used.", in.Code)
		}
		c, err := s.classes.Get(tx, in.ClassID)
		if err != nil {
			return fault.Invalid("class_id", "Choose a class.")
		}
		detail := fmt.Sprintf("%s, class %s, %g m², %d locations, classification every %d months", in.Label(), c.Name, in.Area, in.Locations, in.Months)
		if id == 0 {
			if !c.Active {
				return fault.Invalid("class_id", "Choose a class that is in use.")
			}
			if StateNames[in.State] == "" {
				return fault.Invalid("state", "Choose the present state.")
			}
			in.Active = true
			if err := s.rooms.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			if err := s.changes.Insert(tx, &Change{RoomID: id, State: in.State, Reason: "Room added", By: actor}); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "created", "room", id, detail+", "+StateNames[in.State])
		}
		old, err := s.rooms.Get(tx, id)
		if err != nil {
			return err
		}
		if in.ClassID != old.ClassID && !c.Active {
			return fault.Invalid("class_id", "Choose a class that is in use.")
		}
		if !in.Active {
			if x, open := s.excs.First(tx, func(x Excursion) bool { return x.RoomID == id && x.Status != Closed }); open {
				return fault.Invalid("active", "Close %s first.", x.No())
			}
			if l, open := s.lots.First(tx, func(l Lot) bool { return l.RoomID == id && l.To.IsZero() }); open {
				return fault.Invalid("active", "End lot %s first.", l.Code)
			}
			if p, used := s.points.First(tx, func(p Point) bool { return p.Active && (p.RoomID == id || p.Against == id && p.Kind == Pressure) }); used {
				return fault.Invalid("active", "Point %s still belongs to this room. Take it out of use first.", p.Code)
			}
		}
		in.Meta, in.State = old.Meta, old.State
		if err := s.rooms.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "room", id, fmt.Sprintf("%s, active %t", detail, in.Active))
	})
	return id, err
}

// SetState changes the occupancy state of a room from a time on.
func (s *Service) SetState(actor string, id int64, state string, at time.Time, reason string) error {
	now := time.Now()
	if StateNames[state] == "" {
		return fault.Invalid("state", "Choose a state.")
	}
	if at.After(now.Add(time.Minute)) {
		return fault.Invalid("at", "The time is in the future.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.rooms.Get(tx, id)
		if err != nil {
			return err
		}
		if r.State == state {
			return fault.Invalid("state", "The room is already in this state.")
		}
		if state != Operation {
			if l, open := s.lots.First(tx, func(l Lot) bool { return l.RoomID == id && l.To.IsZero() }); open {
				return fault.Invalid("state", "Lot %s is still open in this room. End it first.", l.Code)
			}
		}
		h, err := s.historyOf(tx, id)
		if err != nil {
			return err
		}
		if last := h.changes[len(h.changes)-1]; !at.After(last.At) {
			return fault.Invalid("at", "The state was changed last on %s.", last.At.Local().Format(showLayout))
		}
		if e := s.edge(tx, now); at.Before(e) {
			return fault.Invalid("at", "Days before %s are closed.", e.Local().Format(showLayout))
		}
		if err := s.changes.Insert(tx, &Change{RoomID: id, At: at.UTC(), State: state, Reason: reason, By: actor}); err != nil {
			return err
		}
		r.State = state
		if err := s.rooms.Update(tx, &r); err != nil {
			return err
		}
		if err := s.audit.Add(tx, actor, "changed the state", "room", id, fmt.Sprintf("%s from %s: %s", StateNames[state], at.Local().Format(showLayout), reason)); err != nil {
			return err
		}
		for _, p := range s.points.List(tx, func(p Point) bool { return p.RoomID == id }) {
			if _, err := s.work(tx, p, at, true); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p Point) check() error {
	if !codePattern.MatchString(p.Code) {
		return fault.Invalid("code", "Use letters, digits, dots, hyphens and underscores only.")
	}
	if !slices.Contains(Kinds, p.Kind) {
		return fault.Invalid("kind", "Choose what is measured.")
	}
	if p.Particles() {
		return nil
	}
	if p.ActionLow == nil && p.AlertLow == nil && p.AlertHigh == nil && p.ActionHigh == nil {
		return fault.Invalid("action_low", "Enter at least one limit.")
	}
	// The limits must rise from the lower action limit to the upper one.
	var last *float64
	for _, x := range []struct {
		field string
		v     *float64
	}{{"action_low", p.ActionLow}, {"alert_low", p.AlertLow}, {"alert_high", p.AlertHigh}, {"action_high", p.ActionHigh}} {
		if x.v == nil {
			continue
		}
		if last != nil && *x.v <= *last {
			return fault.Invalid(x.field, "The limits must rise: lower action, lower alert, upper alert, upper action.")
		}
		last = x.v
	}
	return nil
}

func show(v *float64) string {
	if v == nil {
		return "none"
	}
	return text(*v)
}

// SavePoint adds a point (id 0) or changes one. New limits need a reason and
// apply to all of the day on which they are entered.
func (s *Service) SavePoint(actor string, id int64, in Point, reason string) (int64, error) {
	in.Code = code(in.Code)
	if in.Particles() {
		in.ActionLow, in.AlertLow, in.AlertHigh, in.ActionHigh = nil, nil, nil, nil
	}
	if in.Kind != Pressure {
		in.Against = 0
	}
	if err := in.check(); err != nil {
		return 0, err
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.points.First(tx, func(p Point) bool { return p.Code == in.Code && p.ID != id }); dup {
			return fault.Invalid("code", "Code %s is already used.", in.Code)
		}
		r, err := s.rooms.Get(tx, in.RoomID)
		if err != nil || (!r.Active && in.Active) {
			return fault.Invalid("room_id", "Choose a room that is in use.")
		}
		if in.Against != 0 {
			if in.Against == in.RoomID {
				return fault.Invalid("against", "The pressure is measured against another room or outside.")
			}
			if _, err := s.rooms.Get(tx, in.Against); err != nil {
				return fault.Invalid("against", "Choose a room.")
			}
		}
		detail := fmt.Sprintf("%s in %s, %s, limits %s, %s, %s, %s, delay %d min, gap %d min, sensor %s, calibration due %s, active %t", in.Code, r.Code, in.KindName(),
			show(in.ActionLow), show(in.AlertLow), show(in.AlertHigh), show(in.ActionHigh), in.Delay, in.Gap, in.Sensor, in.CalDue.Local().Format("2 Jan 2006"), in.Active || id == 0)
		if id == 0 {
			in.Active = true
			if err := s.points.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "created", "point", id, detail)
		}
		old, err := s.points.Get(tx, id)
		if err != nil {
			return err
		}
		used := s.days.Count(tx, func(d Day) bool { return d.PointID == id }) > 0
		if used && (in.Kind != old.Kind || in.RoomID != old.RoomID || in.Against != old.Against) {
			return fault.Invalid("kind", "There are readings already. Add a new point for another room or measurement.")
		}
		if reason == "" {
			return fault.Invalid("reason", "Enter why the point is changed.")
		}
		if x, open := s.excs.First(tx, func(x Excursion) bool { return x.PointID == id && (x.Status == Open || x.Status == Acknowledged) }); open && !in.Active {
			return fault.Invalid("active", "Assess %s first.", x.No())
		}
		in.Meta = old.Meta
		if err := s.points.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "point", id, reason+". Now "+detail)
	})
	return id, err
}

// PointRow is a point with its present state.
type PointRow struct {
	Point
	Room     Room
	Other    string // room on the other side of a pressure sensor
	Now      Reading
	Seen     bool
	Silent   bool // the latest reading is too old
	Level    int64
	Limits   Limits
	CalState string // valid, soon, over or none
	State    string // of the room
}

// Status is the state in words.
func (r PointRow) Status() string {
	switch {
	case !r.Active:
		return "Not in use"
	case !r.Seen:
		return "No data yet"
	case r.State == Shut:
		return "Not controlled"
	case r.Silent:
		return "No data"
	case r.Level == 2:
		return "Action limit"
	case r.Level == 1:
		return "Alert limit"
	}
	return "Within limits"
}

// Colour is the badge for the status.
func (r PointRow) Colour() string {
	switch r.Status() {
	case "Action limit":
		return "bad"
	case "Alert limit", "No data":
		return "warn"
	case "Within limits":
		return "good"
	}
	return "muted"
}

// Range is the allowed range in words.
func (l Limits) Range() string {
	action, alert := "", ""
	switch {
	case l.ActionLow != nil && l.ActionHigh != nil:
		action = text(*l.ActionLow) + " to " + text(*l.ActionHigh)
	case l.ActionLow != nil:
		action = "at least " + text(*l.ActionLow)
	case l.ActionHigh != nil:
		action = "at most " + text(*l.ActionHigh)
	}
	switch {
	case l.AlertLow != nil && l.AlertHigh != nil:
		alert = "alert below " + text(*l.AlertLow) + " or above " + text(*l.AlertHigh)
	case l.AlertLow != nil:
		alert = "alert below " + text(*l.AlertLow)
	case l.AlertHigh != nil:
		alert = "alert above " + text(*l.AlertHigh)
	}
	switch {
	case action == "" && alert == "":
		return "no limits"
	case action == "" || alert == "":
		return action + alert
	}
	return action + ", " + alert
}

func dueState(due time.Time, c Settings, now time.Time) string {
	switch {
	case due.IsZero():
		return "none"
	case !now.Before(due.AddDate(0, 0, 1)): // valid on the last day
		return "over"
	case due.Before(now.AddDate(0, 0, int(c.SoonDays))):
		return "soon"
	}
	return "valid"
}

// pointRows returns the points that keep accepts with their present state.
func (s *Service) pointRows(tx *store.Tx, keep func(Point) bool) []PointRow {
	points := s.points.List(tx, keep)
	last := map[int64]Reading{}
	for _, p := range points {
		last[p.ID] = Reading{}
	}
	s.readings.Count(tx, func(r Reading) bool {
		if old, ok := last[r.PointID]; ok && r.Bad == "" && r.At.After(old.At) {
			last[r.PointID] = r
		}
		return false
	})
	c, now := s.config(tx), time.Now()
	out := make([]PointRow, 0, len(points))
	for _, p := range points {
		x := PointRow{Point: p, Now: last[p.ID], CalState: dueState(p.CalDue, c, now), Other: "outside"}
		x.Seen = x.Now.ID != 0
		if r, err := s.rooms.Get(tx, p.RoomID); err == nil {
			x.Room, x.State = r, r.State
			if class, err := s.classes.Get(tx, r.ClassID); err == nil {
				x.Limits = p.Limits(class, r.State)
			}
		}
		if r, err := s.rooms.Get(tx, p.Against); err == nil {
			x.Other = r.Code
		}
		if x.Seen {
			x.Silent = now.Sub(x.Now.At) > p.gap()
			x.Level = x.Limits.Judge(x.Now.Value)
		}
		out = append(out, x)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Room.Code != out[b].Room.Code {
			return out[a].Room.Code < out[b].Room.Code
		}
		return slices.Index(Kinds, out[a].Kind) < slices.Index(Kinds, out[b].Kind)
	})
	return out
}

// Points returns all points.
func (s *Service) Points() ([]PointRow, error) {
	var out []PointRow
	err := s.db.View(func(tx *store.Tx) error { out = s.pointRows(tx, nil); return nil })
	return out, err
}

// RoomRow is a room with its present state.
type RoomRow struct {
	Room
	Class     Class
	Points    []PointRow // in use
	Open      int        // excursions that are not closed
	Lots      []Lot      // in the room now
	Tested    Test       // latest approved classification
	TestDue   time.Time
	TestState string   // valid, soon, over, failed, never or none
	Missing   []string // why no lot may be started
	Dew       float64
	HasDew    bool
}

// StateName is the occupancy state in words.
func (r RoomRow) StateName() string { return StateNames[r.State] }

// Ready tells whether a lot may be started.
func (r RoomRow) Ready() bool { return len(r.Missing) == 0 }

// Status is the worst state of the points in words.
func (r RoomRow) Status() string {
	if !r.Active {
		return "Not in use"
	}
	if r.State == Shut {
		return "Shut down"
	}
	level, silent, seen := int64(0), false, false
	for _, p := range r.Points {
		seen = seen || p.Seen
		if p.Silent || !p.Seen {
			silent = true
			continue
		}
		level = max(level, p.Level)
	}
	switch {
	case level == 2:
		return "Action limit"
	case level == 1:
		return "Alert limit"
	case !seen:
		return "No data yet"
	case silent:
		return "Data missing"
	}
	return "Within limits"
}

// Colour is the badge for the status.
func (r RoomRow) Colour() string {
	switch r.Status() {
	case "Action limit":
		return "bad"
	case "Alert limit", "Data missing":
		return "warn"
	case "Within limits":
		return "good"
	}
	return "muted"
}

func (s *Service) roomRows(tx *store.Tx, keep func(Room) bool) []RoomRow {
	c, now := s.config(tx), time.Now()
	points := map[int64][]PointRow{}
	for _, p := range s.pointRows(tx, func(p Point) bool { return p.Active }) {
		points[p.RoomID] = append(points[p.RoomID], p)
	}
	var out []RoomRow
	for _, r := range s.rooms.List(tx, keep) {
		x := RoomRow{Room: r, Points: points[r.ID]}
		if class, err := s.classes.Get(tx, r.ClassID); err == nil {
			x.Class = class
		}
		x.Lots = s.lots.List(tx, func(l Lot) bool { return l.RoomID == r.ID && l.To.IsZero() })
		for _, t := range s.tests.List(tx, func(t Test) bool { return t.RoomID == r.ID && t.Status == Approved }) {
			if !t.At.Before(x.Tested.At) {
				x.Tested = t
			}
		}
		switch {
		case r.Months == 0:
			x.TestState = "none"
		case x.Tested.ID == 0:
			x.TestState = "never"
		case !x.Tested.Pass:
			x.TestState = "failed"
		default:
			x.TestDue = startOfDay(x.Tested.At).AddDate(0, int(r.Months), 0)
			x.TestState = dueState(x.TestDue, c, now)
		}
		excs := s.excs.List(tx, func(e Excursion) bool { return e.RoomID == r.ID && e.Status != Closed })
		x.Open = len(excs)

		var temp, humid *float64
		for _, p := range x.Points {
			if p.Seen && !p.Silent {
				v := p.Now.Value
				if p.Kind == Temperature && temp == nil {
					temp = &v
				}
				if p.Kind == Humidity && humid == nil {
					humid = &v
				}
			}
		}
		if temp != nil && humid != nil {
			x.Dew, x.HasDew = DewPoint(*temp, *humid)
		}

		missing := func(format string, args ...any) { x.Missing = append(x.Missing, fmt.Sprintf(format, args...)) }
		if r.State != Operation {
			missing("The room is not in operation.")
		}
		switch x.TestState {
		case "never":
			missing("The room has never been classified.")
		case "failed":
			missing("The last classification %s was not passed.", x.Tested.No())
		case "over":
			missing("The classification was due on %s.", x.TestDue.Local().Format("2 Jan 2006"))
		}
		if len(x.Points) == 0 {
			missing("There is no measuring point.")
		}
		for _, p := range x.Points {
			switch {
			case !p.Seen || p.Silent:
				missing("%s has no current value.", p.Code)
			case p.Level == 2:
				missing("%s is beyond its action limit.", p.Code)
			}
			if p.CalState == "over" {
				missing("The calibration of %s has expired.", p.Code)
			}
		}
		for _, e := range excs {
			if e.Level == 2 && (e.Status == Open || e.Status == Acknowledged) {
				missing("%s has not been assessed.", e.No())
			}
		}
		out = append(out, x)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Code < out[b].Code })
	return out
}

// Rooms returns all rooms.
func (s *Service) Rooms() ([]RoomRow, error) {
	var out []RoomRow
	err := s.db.View(func(tx *store.Tx) error { out = s.roomRows(tx, nil); return nil })
	return out, err
}

// Step is a room in the pressure cascade.
type Step struct {
	Room  RoomRow
	Pa    float64 // above outside
	Known bool
}

// Cascade adds up the pressure differences from outside to every room, the
// highest pressure first. If several ways lead to a room, the shortest one counts.
func Cascade(rooms []RoomRow) []Step {
	type edge struct {
		to int64
		pa float64
	}
	links := map[int64][]edge{}
	for _, r := range rooms {
		for _, p := range r.Points {
			if p.Kind == Pressure && p.Seen && !p.Silent {
				links[p.Against] = append(links[p.Against], edge{r.ID, p.Now.Value})
				links[r.ID] = append(links[r.ID], edge{p.Against, -p.Now.Value})
			}
		}
	}
	level := map[int64]float64{0: 0}
	for queue := []int64{0}; len(queue) > 0; queue = queue[1:] {
		for _, e := range links[queue[0]] {
			if _, done := level[e.to]; !done {
				level[e.to] = level[queue[0]] + e.pa
				queue = append(queue, e.to)
			}
		}
	}
	var out []Step
	for _, r := range rooms {
		if r.Active {
			pa, ok := level[r.ID]
			out = append(out, Step{r, pa, ok})
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Known != out[b].Known {
			return out[a].Known
		}
		return out[a].Pa > out[b].Pa
	})
	return out
}

// RoomPage is everything about one room.
type RoomPage struct {
	RoomRow
	All     []PointRow // also those that are no longer in use
	Excs    []ExcursionRow
	Recent  []Lot
	Tests   []Test
	Changes []Change
	History []audit.Entry
}

// RoomPage returns a room with its records.
func (s *Service) RoomPage(id int64) (RoomPage, error) {
	var p RoomPage
	err := s.db.View(func(tx *store.Tx) error {
		list := s.roomRows(tx, func(r Room) bool { return r.ID == id })
		if len(list) == 0 {
			return store.ErrNotFound
		}
		p.RoomRow = list[0]
		p.All = s.pointRows(tx, func(x Point) bool { return x.RoomID == id })
		p.Excs = s.excursionRows(tx, func(e Excursion) bool { return e.RoomID == id })
		p.Excs = p.Excs[:min(len(p.Excs), 20)]
		p.Recent = s.lots.List(tx, func(l Lot) bool { return l.RoomID == id })
		sort.SliceStable(p.Recent, func(a, b int) bool { return p.Recent[a].From.After(p.Recent[b].From) })
		p.Recent = p.Recent[:min(len(p.Recent), 20)]
		p.Tests = s.tests.List(tx, func(t Test) bool { return t.RoomID == id })
		sort.SliceStable(p.Tests, func(a, b int) bool { return p.Tests[a].At.After(p.Tests[b].At) })
		p.Changes = s.changes.List(tx, func(c Change) bool { return c.RoomID == id })
		sort.SliceStable(p.Changes, func(a, b int) bool { return p.Changes[a].At.After(p.Changes[b].At) })
		p.Changes = p.Changes[:min(len(p.Changes), 20)]
		p.History = s.audit.For(tx, "room", id)
		p.History = p.History[:min(len(p.History), 30)]
		return nil
	})
	return p, err
}

// PointPage is a point with its readings of a period.
type PointPage struct {
	PointRow
	Readings []Reading
	Days     []Day // the latest first
	Excs     []ExcursionRow
	History  []audit.Entry
}

// PointPage returns a point with its readings since from.
func (s *Service) PointPage(id int64, from time.Time) (PointPage, error) {
	var p PointPage
	err := s.db.View(func(tx *store.Tx) error {
		list := s.pointRows(tx, func(x Point) bool { return x.ID == id })
		if len(list) == 0 {
			return store.ErrNotFound
		}
		p.PointRow = list[0]
		for _, r := range s.valid(tx, id) {
			if !r.At.Before(from) {
				p.Readings = append(p.Readings, r)
			}
		}
		p.Days = s.days.List(tx, func(d Day) bool { return d.PointID == id })
		sort.Slice(p.Days, func(a, b int) bool { return p.Days[a].Day > p.Days[b].Day })
		p.Excs = s.excursionRows(tx, func(e Excursion) bool { return e.PointID == id })
		p.Excs = p.Excs[:min(len(p.Excs), 20)]
		p.History = s.audit.For(tx, "point", id)
		p.History = p.History[:min(len(p.History), 30)]
		return nil
	})
	return p, err
}
