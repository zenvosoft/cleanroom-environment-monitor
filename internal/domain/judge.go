package domain

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/store"
)

const (
	dayLayout  = "2006-01-02"
	showLayout = "2 Jan 2006 15:04"
)

// text writes a value with as many digits as make sense for it.
func text(v float64) string {
	if math.Abs(v) >= 1000 {
		return strconv.FormatFloat(math.Round(v), 'f', -1, 64)
	}
	return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

func (p Point) gap() time.Duration { return time.Duration(p.Gap) * time.Minute }

// history knows the state of a room at any time and the limits of its class.
type history struct {
	class   Class
	changes []Change // ordered by time, the first one without a time
}

func (h history) at(t time.Time) string {
	state := Shut
	for _, c := range h.changes {
		if c.At.After(t) {
			break
		}
		state = c.State
	}
	return state
}

// next is the first change of state after t and before end, or end.
func (h history) next(t, end time.Time) time.Time {
	for _, c := range h.changes {
		if c.At.After(t) && c.At.Before(end) {
			return c.At
		}
	}
	return end
}

func (h history) judge(p Point, t time.Time, v float64) (level int64, state string) {
	state = h.at(t)
	return p.Limits(h.class, state).Judge(v), state
}

func (s *Service) historyOf(tx *store.Tx, room int64) (history, error) {
	r, err := s.rooms.Get(tx, room)
	if err != nil {
		return history{}, err
	}
	c, err := s.classes.Get(tx, r.ClassID)
	if err != nil {
		return history{}, err
	}
	list := s.changes.List(tx, func(c Change) bool { return c.RoomID == room })
	sort.SliceStable(list, func(a, b int) bool { return list[a].At.Before(list[b].At) })
	return history{c, list}, nil
}

// figures adds up the days of a point from its readings, ordered by time.
//
//	A reading is valid until the next one, at most for the gap. The latest one
//	counts when the next one has arrived. Only controlled time counts: hours in
//	which the room was shut down are left out.
func figures(p Point, h history, list []Reading) map[string]Day {
	out := map[string]Day{}
	for i, r := range list {
		if h.at(r.At) != Shut {
			day := r.At.Local().Format(dayLayout)
			d, ok := out[day]
			if !ok || d.Count == 0 {
				d.Min, d.Max = r.Value, r.Value
			}
			d.PointID, d.Day = p.ID, day
			d.Count++
			d.Min, d.Max = min(d.Min, r.Value), max(d.Max, r.Value)
			out[day] = d
		}
		if i == len(list)-1 {
			break
		}
		from := r.At
		end := from.Add(min(list[i+1].At.Sub(from), p.gap()))
		for from.Before(end) {
			to := h.next(from, end)
			if midnight := startOfDay(from).AddDate(0, 0, 1); midnight.Before(to) {
				to = midnight
			}
			level, state := h.judge(p, from, r.Value)
			if state != Shut {
				day := from.Local().Format(dayLayout)
				d := out[day]
				d.PointID, d.Day = p.ID, day
				if d.Count == 0 { // the value of the evening before
					d.Min, d.Max = r.Value, r.Value
					d.Count = 1
				}
				d.Min, d.Max = min(d.Min, r.Value), max(d.Max, r.Value)
				hours := to.Sub(from).Hours()
				d.Hours += hours
				d.Sum += r.Value * hours
				switch level {
				case 1:
					d.Alert += hours
				case 2:
					d.Action += hours
				}
				out[day] = d
			}
			from = to
		}
	}
	return out
}

// valid returns the readings of a point that count, ordered by time.
func (s *Service) valid(tx *store.Tx, id int64) []Reading {
	list := s.readings.List(tx, func(r Reading) bool { return r.PointID == id && r.Bad == "" })
	sort.SliceStable(list, func(a, b int) bool { return list[a].At.Before(list[b].At) })
	return list
}

// edge is the time from which all readings are still there.
func (s *Service) edge(tx *store.Tx, now time.Time) time.Time {
	c := s.config(tx)
	t := startOfDay(now).AddDate(0, 0, -int(c.KeepDays))
	if c.PrunedTo.After(t) {
		return c.PrunedTo
	}
	return t
}

// before is the time of the last reading before t.
func before(list []Reading, t time.Time) (time.Time, bool) {
	i := sort.Search(len(list), func(i int) bool { return !list[i].At.Before(t) })
	if i == 0 {
		return time.Time{}, false
	}
	return list[i-1].At, true
}

// refresh works out the days of a point again from the one on which the reading
// before from was the valid one.
func (s *Service) refresh(tx *store.Tx, p Point, h history, list []Reading, from time.Time) error {
	if t, ok := before(list, from); ok {
		from = t
	}
	first := startOfDay(from).Format(dayLayout)
	fresh := figures(p, h, list)
	for _, old := range s.days.List(tx, func(d Day) bool { return d.PointID == p.ID && d.Day >= first }) {
		d, ok := fresh[old.Day]
		if !ok {
			if err := s.days.Delete(tx, old.ID); err != nil {
				return err
			}
			continue
		}
		delete(fresh, old.Day)
		if d.Meta = old.Meta; d == old {
			continue
		}
		if err := s.days.Update(tx, &d); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(fresh))
	for name := range fresh {
		if name >= first {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		d := fresh[name]
		if err := s.days.Insert(tx, &d); err != nil {
			return err
		}
	}
	return nil
}

// episode is a time in which a value was beyond a limit.
type episode struct {
	from, to     time.Time
	worst, limit float64
	ended        bool
}

// episodes finds the times in which a value was at least as far beyond the limits
// as level, on the low or the high side. A time ends with the first value within
// the limits, when the room is shut down, or at the last value before a gap.
func episodes(p Point, h history, list []Reading, level int64, low bool) []episode {
	var out []episode
	var cur *episode
	at := time.Time{}
	finish := func(t time.Time) {
		cur.to, cur.ended = t, true
		out, cur = append(out, *cur), nil
	}
	for _, r := range list {
		if cur != nil && r.At.Sub(at) > p.gap() {
			finish(at)
		}
		if cur != nil {
			// The room may have been shut down between two values.
			if t := h.next(at, r.At); t.Before(r.At) && h.at(t) == Shut {
				finish(t)
			}
		}
		at = r.At
		l := p.Limits(h.class, h.at(r.At))
		limit := l.AlertHigh
		if low {
			limit = l.AlertLow
		}
		if level == 2 || limit == nil {
			if limit = l.ActionHigh; low {
				limit = l.ActionLow
			}
		}
		beyond := limit != nil && (low && r.Value < *limit || !low && r.Value > *limit)
		switch {
		case beyond && cur == nil:
			cur = &episode{from: r.At, to: r.At, worst: r.Value, limit: *limit}
		case beyond:
			cur.to = r.At
			if low {
				cur.worst = min(cur.worst, r.Value)
			} else {
				cur.worst = max(cur.worst, r.Value)
			}
		case cur != nil:
			finish(r.At)
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// judge raises excursions for the times beyond a limit that end at from or later.
// It returns the numbers of those that are new or got worse.
func (s *Service) judge(tx *store.Tx, p Point, h history, list []Reading, from time.Time) ([]string, error) {
	var out []string
	for _, low := range []bool{true, false} {
		for _, level := range []int64{2, 1} {
			found := episodes(p, h, list, level, low)
			for i, e := range found {
				fresh := !e.to.Before(from)
				if !fresh && i < len(found)-1 {
					continue
				}
				no, err := s.raise(tx, p, e, level, low, fresh)
				if err != nil {
					return nil, err
				}
				if no != "" {
					out = append(out, no)
				}
			}
		}
	}
	return out, nil
}

// raise opens an excursion, or adds a time to the one that nobody has assessed
// yet. What was assessed already is not raised again, unless it went on or turns
// out to be worse. A time that is not fresh only completes an excursion that is
// known, because its end may show only later.
func (s *Service) raise(tx *store.Tx, p Point, e episode, level int64, low, fresh bool) (string, error) {
	delay := time.Duration(p.Delay) * time.Minute
	if e.to.Sub(e.from) < delay {
		return "", nil
	}
	for _, x := range s.excs.List(tx, func(x Excursion) bool {
		return x.PointID == p.ID && x.Low == low && (x.Status == Assessed || x.Status == Closed) && !x.From.After(e.to) && !x.Last.Before(e.from)
	}) {
		if level > x.Level {
			continue
		}
		if !e.to.After(x.Last) {
			return "", nil
		}
		if e.from = x.Last; e.to.Sub(e.from) < delay {
			return "", nil
		}
	}
	x, open := s.excs.First(tx, func(x Excursion) bool {
		return x.PointID == p.ID && x.Low == low && (x.Status == Open || x.Status == Acknowledged)
	})
	if open {
		old := x
		if e.from.After(x.Last) || e.to.Before(x.From) {
			x.Times++
		}
		if e.from.Before(x.From) {
			x.From = e.from.UTC()
		}
		if !e.to.Before(x.Last) {
			x.Last, x.Ended = e.to.UTC(), e.ended
		}
		if low {
			x.Worst = min(x.Worst, e.worst)
		} else {
			x.Worst = max(x.Worst, e.worst)
		}
		if level > x.Level {
			x.Level, x.Limit, x.Status = level, e.limit, Open
		}
		if x == old {
			return "", nil
		}
		if err := s.excs.Update(tx, &x); err != nil {
			return "", err
		}
		if x.Level > old.Level {
			return x.No(), s.audit.Add(tx, "system", "action limit passed", "excursion", x.ID, fmt.Sprintf("%s: %s %s", p.Code, text(e.worst), p.Unit()))
		}
		return "", nil
	}
	if !fresh {
		return "", nil
	}
	x = Excursion{PointID: p.ID, RoomID: p.RoomID, Level: level, Low: low, Status: Open, From: e.from.UTC(), Last: e.to.UTC(), Ended: e.ended, Times: 1, Worst: e.worst, Limit: e.limit}
	if err := s.excs.Insert(tx, &x); err != nil {
		return "", err
	}
	name := "alert"
	if level == 2 {
		name = "action"
	}
	return x.No(), s.audit.Add(tx, "system", "raised", "excursion", x.ID, fmt.Sprintf("%s: %s %s %s, %s limit %s", p.Code, p.KindName(), text(x.Worst), p.Unit(), name, text(x.Limit)))
}

// DewPoint is the temperature at which the moisture of the air condenses, by the
// Magnus formula over water:
//
//	g = ln(rh ÷ 100) + 17.62 t ÷ (243.12 + t); dew point = 243.12 g ÷ (17.62 - g)
func DewPoint(t, rh float64) (float64, bool) {
	if rh <= 0 || rh > 100 || t < -45 || t > 60 {
		return 0, false
	}
	g := math.Log(rh/100) + 17.62*t/(243.12+t)
	return 243.12 * g / (17.62 - g), true
}
