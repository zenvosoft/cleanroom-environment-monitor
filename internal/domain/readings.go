package domain

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/fault"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/store"
)

const maxBatch = 5000

// Input is a new reading of the point with a code. A particle count can be sent
// with the volume of the sample instead of a value per m³.
type Input struct {
	Point string
	Value *float64
	Count *float64
	Reading
}

// Stored tells what became of new readings.
type Stored struct {
	Stored     int      `json:"stored"`
	Repeated   int      `json:"repeated"`
	Excursions []string `json:"excursions"`
}

// complete works out the value and refuses what cannot be true.
func (in *Input) complete(p Point) error {
	r := &in.Reading
	switch {
	case in.Count != nil && !p.Particles():
		return fmt.Errorf("only particles are sent as a count")
	case in.Count != nil && in.Value != nil:
		return fmt.Errorf("send a count or a value, not both")
	case in.Count != nil:
		if r.Litres <= 0 || r.Litres > 100000 {
			return fmt.Errorf("give the volume of the sample in litres with the count")
		}
		r.Count = *in.Count
		r.Value = *in.Count / r.Litres * 1000
	case in.Value != nil:
		r.Value, r.Count, r.Litres = *in.Value, 0, 0
	default:
		return fmt.Errorf("there is no value")
	}
	low, high := 0.0, 1e12
	switch p.Kind {
	case Pressure:
		low, high = -2000, 2000
	case Humidity:
		high = 100
	case Temperature:
		low, high = -60, 100
	}
	if math.IsNaN(r.Value) || r.Value < low || r.Value > high {
		return fmt.Errorf("%s must be between %g and %g %s", p.KindName(), low, high, p.Unit())
	}
	return nil
}

// AddReadings stores readings, works out the days again and raises excursions.
// One wrong reading stops the whole batch. from names a person or a file and goes
// into the audit trail; readings of the API are not listed there one by one.
func (s *Service) AddReadings(actor, from string, list []Input) (Stored, error) {
	out := Stored{Excursions: []string{}}
	if len(list) == 0 {
		return out, fault.Invalid("", "There is no reading to store.")
	}
	if len(list) > maxBatch {
		return out, fault.Invalid("", "Send at most %d readings at a time.", maxBatch)
	}
	now := time.Now()
	type work struct {
		p     Point
		have  map[int64]float64
		first time.Time // earliest new reading
	}
	err := s.db.Update(func(tx *store.Tx) error {
		edge := s.edge(tx, now)
		points := map[string]*work{}
		for i, in := range list {
			wrong := func(format string, args ...any) error {
				msg := fmt.Sprintf(format, args...)
				if len(list) > 1 {
					msg = fmt.Sprintf("Reading %d: %s", i+1, msg)
				}
				return fault.Invalid("", "%s", msg)
			}
			key := code(in.Point)
			w := points[key]
			if w == nil {
				p, ok := s.points.First(tx, func(p Point) bool { return p.Code == key })
				if !ok {
					return wrong("there is no point %q.", in.Point)
				}
				if !p.Active {
					return wrong("point %s is not in use.", key)
				}
				w = &work{p: p, have: map[int64]float64{}}
				for _, r := range s.valid(tx, p.ID) {
					w.have[r.At.Unix()] = r.Value
				}
				points[key] = w
			}
			if err := in.complete(w.p); err != nil {
				return wrong("%s: %v.", key, err)
			}
			r := in.Reading
			r.PointID, r.At = w.p.ID, r.At.UTC().Truncate(time.Second)
			switch {
			case r.At.After(now.Add(5 * time.Minute)):
				return wrong("%s: the time %s is in the future.", key, r.At.Local().Format(showLayout))
			case r.At.Before(edge):
				return wrong("%s: readings are kept since %s, this one is older.", key, edge.Local().Format(showLayout))
			}
			if old, ok := w.have[r.At.Unix()]; ok {
				if old == r.Value {
					out.Repeated++
					continue
				}
				return wrong("%s has another value at the same time, %s.", key, text(old))
			}
			w.have[r.At.Unix()] = r.Value
			if err := s.readings.Insert(tx, &r); err != nil {
				return err
			}
			if w.first.IsZero() || r.At.Before(w.first) {
				w.first = r.At
			}
			out.Stored++
		}
		keys := make([]string, 0, len(points))
		for k, w := range points {
			if !w.first.IsZero() {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			w := points[k]
			raised, err := s.work(tx, w.p, w.first, true)
			if err != nil {
				return err
			}
			out.Excursions = append(out.Excursions, raised...)
			if from != "" {
				if err := s.audit.Add(tx, actor, "added readings", "point", w.p.ID, from); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return out, err
}

// work brings the days and, if wanted, the excursions of a point up to date.
func (s *Service) work(tx *store.Tx, p Point, from time.Time, judge bool) ([]string, error) {
	h, err := s.historyOf(tx, p.RoomID)
	if err != nil {
		return nil, err
	}
	list := s.valid(tx, p.ID)
	if err := s.refresh(tx, p, h, list, from); err != nil || !judge {
		return nil, err
	}
	return s.judge(tx, p, h, list, from)
}

// Reject declares readings wrong, for example after a fault of a sensor. They
// stay visible but do not count any more. Excursions that they raised stay too,
// because somebody has to explain them.
func (s *Service) Reject(actor string, point int64, from, to time.Time, reason string) (int, error) {
	n := 0
	if to.Before(from) {
		return 0, fault.Invalid("", "The end is before the start.")
	}
	to = to.Add(time.Minute - time.Second) // the minute that was entered belongs to it
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.points.Get(tx, point)
		if err != nil {
			return err
		}
		if e := s.edge(tx, time.Now()); from.Before(e) {
			return fault.Invalid("", "Days before %s are closed, their readings are no longer complete.", e.Local().Format(showLayout))
		}
		for _, r := range s.valid(tx, point) {
			if r.At.Before(from) || r.At.After(to) {
				continue
			}
			r.Bad, r.BadBy = reason, actor
			if err := s.readings.Update(tx, &r); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return fault.Invalid("", "There are no valid readings in this time.")
		}
		if _, err := s.work(tx, p, from, false); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "declared wrong", "point", point, fmt.Sprintf("%d readings from %s to %s: %s", n, from.Local().Format(showLayout), to.Local().Format(showLayout), reason))
	})
	return n, err
}

// Readings returns a point and its readings, the latest first, wrong ones included.
func (s *Service) Readings(id int64) (Point, []Reading, error) {
	var p Point
	var list []Reading
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if p, err = s.points.Get(tx, id); err != nil {
			return err
		}
		list = s.readings.List(tx, func(r Reading) bool { return r.PointID == id })
		sort.SliceStable(list, func(a, b int) bool { return list[a].At.After(list[b].At) })
		return nil
	})
	return p, list, err
}

// Start runs the housekeeping until ctx ends.
func (s *Service) Start(ctx context.Context) error {
	go func() {
		tick := time.NewTicker(6 * time.Hour)
		defer tick.Stop()
		for {
			_ = s.prune(time.Now()) // tried again at the next tick
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return nil
}

// prune deletes old readings. The figures of their days stay. The last reading
// before the edge, its whole day and the reading before that day are kept, so
// that this day can still be worked out again.
func (s *Service) prune(now time.Time) error {
	return s.db.Update(func(tx *store.Tx) error {
		c := s.config(tx)
		edge := startOfDay(now).AddDate(0, 0, -int(c.KeepDays))
		if !edge.After(c.PrunedTo) || s.readings.Count(tx, func(r Reading) bool { return r.At.Before(edge) }) == 0 {
			return nil
		}
		for _, p := range s.points.List(tx, nil) {
			list := s.valid(tx, p.ID)
			keep := edge
			if t, ok := before(list, edge); ok {
				keep = startOfDay(t)
				if t, ok = before(list, keep); ok {
					keep = t
				}
			}
			for _, r := range s.readings.List(tx, func(r Reading) bool { return r.PointID == p.ID && r.At.Before(keep) }) {
				if err := s.readings.Delete(tx, r.ID); err != nil {
					return err
				}
			}
		}
		c.PrunedTo = edge.UTC()
		return s.putConfig(tx, &c)
	})
}
