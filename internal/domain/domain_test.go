package domain

import (
	"math"
	"testing"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/audit"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/store"
)

func ref(v float64) *float64 { return &v }

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.005 {
		t.Errorf("%s is %.4f, want %.4f", what, got, want)
	}
}

func TestISOLimit(t *testing.T) {
	for _, x := range []struct{ class, size, want float64 }{
		{3, 0.5, 35}, {4, 0.5, 352}, {5, 0.5, 3520}, {6, 0.5, 35200}, {7, 0.5, 352000}, {8, 0.5, 3520000}, {5, 0.1, 100000}, {5, 5, 29}, {6, 5, 293}, {7, 5, 2930}, {8, 5, 29300}, {1, 5, 0},
	} {
		if got := ISOLimit(x.class, x.size); got != x.want {
			t.Errorf("ISO %g at %g µm is %g, want %g", x.class, x.size, got, x.want)
		}
	}
}

func TestDewPoint(t *testing.T) {
	v, ok := DewPoint(20, 50)
	if !ok {
		t.Fatal("no dew point")
	}
	near(t, "dew point", v, 9.26)
	v, _ = DewPoint(20, 100)
	near(t, "dew point of saturated air", v, 20)
	if _, ok := DewPoint(20, 0); ok {
		t.Error("dry air has no dew point")
	}
}

func TestLimits(t *testing.T) {
	p := Point{Kind: Humidity, ActionLow: ref(30), AlertLow: ref(35), AlertHigh: ref(55), ActionHigh: ref(60)}
	l := p.Limits(Class{}, Operation)
	for v, want := range map[float64]int64{29: 2, 30: 1, 34: 1, 35: 0, 55: 0, 56: 1, 60: 1, 61: 2} {
		if got := l.Judge(v); got != want {
			t.Errorf("%g is level %d, want %d", v, got, want)
		}
	}
	if p.Limits(Class{}, Shut).Judge(99) != 0 {
		t.Error("limits apply although the room is shut down")
	}
	c := Class{Rest05: 1000, Oper05: 5000, AlertPc: 50}
	p = Point{Kind: Fine}
	if p.Limits(c, Rest).Judge(2000) != 2 || p.Limits(c, Operation).Judge(2000) != 0 || p.Limits(c, Operation).Judge(2600) != 1 {
		t.Error("the particle limits do not follow the occupancy")
	}
}

func TestFiguresLeaveOutShutdown(t *testing.T) {
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.Local)
	p := Point{Kind: Pressure, ActionLow: ref(10), Gap: 120}
	h := history{changes: []Change{{State: Operation}, {At: day.Add(22 * time.Hour), State: Shut}, {At: day.Add(25 * time.Hour), State: Operation}}}
	list := []Reading{{At: day.Add(21 * time.Hour), Value: 8}, {At: day.Add(23 * time.Hour), Value: 5}, {At: day.Add(24*time.Hour + 30*time.Minute), Value: 20}, {At: day.Add(26 * time.Hour), Value: 20}}
	got := figures(p, h, list)
	d := got["2026-03-10"]
	near(t, "controlled hours before the shutdown", d.Hours, 1)
	near(t, "hours beyond the action limit", d.Action, 1)
	near(t, "lowest value", d.Min, 8)
	near(t, "controlled hours after it", got["2026-03-11"].Hours, 1)
	near(t, "mean after it", got["2026-03-11"].Mean(), 20)
}

func TestEpisodes(t *testing.T) {
	at := time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)
	p := Point{Kind: Pressure, ActionLow: ref(10), AlertLow: ref(12), Gap: 15}
	h := history{changes: []Change{{State: Operation}, {At: at.Add(65 * time.Minute), State: Shut}}}
	var list []Reading
	for i, v := range []float64{15, 11, 9, 11, 15, 8, 8} { // every ten minutes
		list = append(list, Reading{At: at.Add(time.Duration(i*10) * time.Minute), Value: v})
	}
	list = append(list, Reading{At: at.Add(70 * time.Minute), Value: 3})
	alert := episodes(p, h, list, 1, true)
	if len(alert) != 2 || alert[0].to.Sub(alert[0].from) != 30*time.Minute || alert[0].worst != 9 {
		t.Fatalf("%+v", alert)
	}
	// The shutdown ends the second one; the value of 3 Pa does not count.
	if !alert[1].ended || alert[1].worst != 8 || !alert[1].to.Equal(at.Add(65*time.Minute)) {
		t.Errorf("%+v", alert[1])
	}
	if action := episodes(p, h, list, 2, true); len(action) != 2 || action[0].to.Sub(action[0].from) != 10*time.Minute {
		t.Errorf("%+v", action)
	}
	if high := episodes(p, h, list, 1, false); len(high) != 0 {
		t.Errorf("%+v", high)
	}
}

func TestCascade(t *testing.T) {
	room := func(id int64, against int64, pa float64) RoomRow {
		p := PointRow{Point: Point{RoomID: id, Kind: Pressure, Against: against}, Now: Reading{Value: pa}, Seen: true}
		return RoomRow{Room: Room{Meta: store.Meta{ID: id}, Active: true}, Points: []PointRow{p}}
	}
	// Room 3 is measured against room 2, room 2 against 1, room 1 against outside.
	// Room 4 is measured against room 5, which has no connection to outside.
	got := Cascade([]RoomRow{room(1, 0, 10), room(3, 2, -5), room(2, 1, 15), room(4, 5, 30)})
	want := []struct {
		id int64
		pa float64
	}{{2, 25}, {3, 20}, {1, 10}}
	for i, w := range want {
		if got[i].Room.ID != w.id || got[i].Pa != w.pa || !got[i].Known {
			t.Errorf("place %d is room %d with %g Pa", i+1, got[i].Room.ID, got[i].Pa)
		}
	}
	if got[3].Known {
		t.Error("the pressure of a room without a connection is known")
	}
}

func TestClassification(t *testing.T) {
	x := Test{Limit05: 3520, Limit5: 29, Litres: 1000}
	near(t, "smallest volume", x.MinLitres(), 689.655)
	near(t, "smallest volume for many particles", Test{Limit05: 3520000}.MinLitres(), 2)
	got := x.places([]Sample{{Place: "A", Count05: 3000, Count5: 20}, {Place: "a", Count05: 4000, Count5: 30}, {Place: "B", Count05: 100, Count5: 30}})
	if len(got) != 2 || got[0].Mean05 != 3500 || got[0].Mean5 != 25 || !got[0].Pass || got[1].Pass {
		t.Errorf("%+v", got)
	}
}

// An excursion that was assessed stays as it is, unless it went on.
func TestExcursionLife(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, audit.New(db))
	if err := db.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	class, err := s.SaveClass("test", 0, Class{Name: "7", Oper05: 1, Source: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	room, err := s.SaveRoom("test", 0, Room{Code: "R", ClassID: class, State: Operation, Locations: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePoint("test", 0, Point{Code: "P", RoomID: room, Kind: Pressure, ActionLow: ref(10), Delay: 5, Gap: 30}, ""); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-6 * time.Hour).Truncate(time.Minute)
	send := func(minute int, pa float64) []string {
		t.Helper()
		out, err := s.AddReadings("test", "", []Input{{Point: "P", Value: &pa, Reading: Reading{At: at.Add(time.Duration(minute) * time.Minute)}}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Excursions
	}
	send(0, 8)
	if got := send(4, 8); len(got) != 0 {
		t.Errorf("raised before the delay: %v", got)
	}
	if got := send(10, 6); len(got) != 1 {
		t.Errorf("not raised: %v", got)
	}
	// The time ends with the last value before a gap.
	send(60, 15)
	p, err := s.ExcursionByID(1)
	if err != nil || !p.Ended || p.Length() != 10*time.Minute || p.Worst != 6 {
		t.Fatalf("%+v %v", p.Excursion, err)
	}
	if closed, err := s.Assess("ann", 1, "door", "empty", "no product", "closed the door"); err != nil || closed {
		t.Fatalf("closed %v, %v", closed, err)
	}
	if s.Decide("ann", 1, true, "") == nil {
		t.Error("ann approved her own assessment")
	}
	if err := s.Decide("bob", 1, true, ""); err != nil {
		t.Fatal(err)
	}
	if got := send(6, 7); len(got) != 0 {
		t.Errorf("a late reading raised it again: %v", got)
	}
	if got := send(20, 7); len(got) != 1 || got[0] != "E-2" {
		t.Errorf("it went on for ten minutes, but raised %v", got)
	}
	// Old readings go, the figures of their days stay.
	before, err := s.Report(at.AddDate(0, 0, -1), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.prune(time.Now().AddDate(0, 0, 100)); err != nil {
		t.Fatal(err)
	}
	after, err := s.Report(at.AddDate(0, 0, -1), time.Now())
	if err != nil || len(after.Rows) != 1 || after.Rows[0].Hours != before.Rows[0].Hours || after.Rows[0].Hours == 0 {
		t.Errorf("%+v, before %+v, %v", after.Rows, before.Rows, err)
	}
}
