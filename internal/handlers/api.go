package handlers

import (
	"encoding/csv"
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/domain"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/fault"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/web"
)

func (s *server) importForm(c *web.Ctx) error {
	return c.Render("import", "Import readings", web.NewForm(nil))
}

func (s *server) importSave(c *web.Ctx) error {
	f := c.Form()
	text, from := f.Values.Get("list"), "from a list"
	if raw, err := c.Upload("file"); err == nil && len(raw) > 0 {
		text, from = strings.TrimPrefix(string(raw), "\ufeff"), "from a file"
	}
	if strings.TrimSpace(text) == "" {
		f.Fail("list", "Choose a file or paste a list.")
	}
	if f.OK() {
		list, err := parseReadings(text)
		var out domain.Stored
		if err == nil {
			for i := range list {
				list[i].By = c.Actor()
			}
			out, err = s.svc.AddReadings(c.Actor(), from, list)
		}
		if err == nil {
			return c.Redirect("/import", "ok", storedText(out))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("import", "Import readings", f)
}

// parseReadings reads a table. With a heading, the columns may have any order;
// without one, they are point, at, value, count, litres and note. The separator is
// a tab, semicolon or comma; with tabs and semicolons, numbers may have a decimal
// comma.
func parseReadings(text string) ([]domain.Input, error) {
	r := csv.NewReader(strings.NewReader(text))
	first, _, _ := strings.Cut(text, "\n")
	for _, x := range "\t;" {
		if strings.ContainsRune(first, x) {
			r.Comma = x
			break
		}
	}
	r.FieldsPerRecord, r.TrimLeadingSpace = -1, r.Comma != '\t'
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fault.Invalid("list", "The list could not be read: %v", err)
	}
	if len(rows) == 0 {
		return nil, fault.Invalid("list", "There is no reading in the list.")
	}
	heading, line := []string{"point", "at", "value", "count", "litres", "note"}, 1
	for _, name := range rows[0] {
		if strings.EqualFold(strings.TrimSpace(name), "point") {
			heading, rows, line = rows[0], rows[1:], 2
			break
		}
	}
	columns := map[string]int{}
	for i, name := range heading {
		name = strings.ToLower(strings.TrimSpace(name))
		switch name {
		case "point", "at", "value", "count", "litres", "note":
			columns[name] = i
		case "", "by", "declared_wrong":
		default:
			return nil, fault.Invalid("list", "Column %q is not known.", name)
		}
	}
	for _, name := range []string{"point", "at"} {
		if _, ok := columns[name]; !ok {
			return nil, fault.Invalid("list", "Column %q is missing.", name)
		}
	}
	var out []domain.Input
	for i, row := range rows {
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		get := func(name string) string {
			if k, ok := columns[name]; ok && k < len(row) {
				return strings.TrimSpace(row[k])
			}
			return ""
		}
		in := domain.Input{Point: get("point")}
		if in.At, err = parseTime(get("at")); err != nil {
			return nil, fault.Invalid("list", "Line %d: write the time as 2026-12-22 06:30 or 2026-12-22T06:30:00Z.", i+line)
		}
		number := func(name string) (*float64, error) {
			v := get(name)
			if v == "" {
				return nil, nil
			}
			if r.Comma != ',' {
				v = strings.Replace(v, ",", ".", 1)
			}
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
				return nil, fault.Invalid("list", "Line %d: %s %q is not a number.", i+line, name, v)
			}
			return &n, nil
		}
		if in.Value, err = number("value"); err != nil {
			return nil, err
		}
		if in.Count, err = number("count"); err != nil {
			return nil, err
		}
		litres, err := number("litres")
		if err != nil {
			return nil, err
		}
		if litres != nil {
			in.Litres = *litres
		}
		if in.Count != nil && *in.Count < 0 {
			return nil, fault.Invalid("list", "Line %d: a count cannot be negative.", i+line)
		}
		if in.Count != nil {
			in.Value = nil // an export holds both, and the count is the measured one
		}
		if in.Note = get("note"); len([]rune(in.Note)) > 300 {
			return nil, fault.Invalid("list", "Line %d: the note is longer than 300 characters.", i+line)
		}
		out = append(out, in)
	}
	if len(out) == 0 {
		return nil, fault.Invalid("list", "There is no reading in the list.")
	}
	return out, nil
}

// parseTime reads a time with a zone, or a local time of this server.
func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	s = strings.Replace(s, "T", " ", 1)
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.Local); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02 15:04", s, time.Local)
}

// timeOrNow reads an optional time of an API call.
func timeOrNow(s string) (time.Time, error) {
	if s == "" {
		return time.Now(), nil
	}
	t, err := parseTime(s)
	if err != nil {
		return t, fault.Invalid("at", "Write the time as 2026-12-22T06:30:00Z.")
	}
	return t, nil
}

type posted struct {
	Readings []struct {
		Point  string   `json:"point"`
		At     string   `json:"at"`
		Value  *float64 `json:"value"`
		Count  *float64 `json:"count"`
		Litres float64  `json:"litres"`
	} `json:"readings"`
}

// apiReadings takes readings of data loggers and particle counters.
func (s *server) apiReadings(c *web.Ctx) error {
	var in posted
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	list := make([]domain.Input, 0, len(in.Readings))
	for _, r := range in.Readings {
		at, err := timeOrNow(r.At)
		if err != nil {
			return err
		}
		list = append(list, domain.Input{Point: r.Point, Value: r.Value, Count: r.Count, Reading: domain.Reading{At: at, Litres: r.Litres}})
	}
	out, err := s.svc.AddReadings(c.Actor(), "", list)
	if err != nil {
		return err
	}
	return c.JSON(200, out)
}

// apiRooms returns the present state of all rooms that are in use.
func (s *server) apiRooms(c *web.Ctx) error {
	list, err := s.svc.Rooms()
	if err != nil {
		return err
	}
	out := []map[string]any{}
	for _, r := range list {
		if !r.Active || (c.Query("room") != "" && !strings.EqualFold(r.Code, c.Query("room"))) {
			continue
		}
		points := []map[string]any{}
		for _, p := range r.Points {
			x := map[string]any{"point": p.Code, "kind": p.Kind, "unit": p.Unit(), "status": p.Status(), "calibration": p.CalState}
			if p.Seen {
				x["value"], x["at"] = math.Round(p.Now.Value*1000)/1000, stamp(p.Now.At)
			}
			points = append(points, x)
		}
		missing := r.Missing
		if missing == nil {
			missing = []string{}
		}
		out = append(out, map[string]any{"room": r.Code, "name": r.Name, "class": r.Class.Name, "state": r.State, "status": r.Status(), "ready": r.Ready(), "missing": missing,
			"open_excursions": r.Open, "lots": lotCodes(r.Lots), "points": points})
	}
	return c.JSON(200, map[string]any{"rooms": out})
}

// apiExcursions returns the excursions that are not closed, or those with a status.
func (s *server) apiExcursions(c *web.Ctx) error {
	list, err := s.svc.Excursions(c.Query("status"), "")
	if err != nil {
		return err
	}
	out := []map[string]any{}
	for _, e := range list {
		out = append(out, map[string]any{"excursion": e.No(), "room": e.Room.Code, "point": e.Point.Code, "kind": e.Point.Kind, "level": level(e.Level), "from": stamp(e.From), "last": stamp(e.Last), "ended": e.Ended,
			"worst": math.Round(e.Worst*1000) / 1000, "limit": e.Limit, "unit": e.Point.Unit(), "status": e.Status, "lots": lotCodes(e.Lots), "impact": e.Impact})
	}
	return c.JSON(200, map[string]any{"excursions": out})
}

type postedLot struct {
	Room    string `json:"room"`
	Lot     string `json:"lot"`
	Product string `json:"product"`
	At      string `json:"at"`
}

// apiLotStart brings a lot into a room. It is refused if the room is not ready;
// only a person can override that.
func (s *server) apiLotStart(c *web.Ctx) error {
	var in postedLot
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	at, err := timeOrNow(in.At)
	if err != nil {
		return err
	}
	in.Lot, in.Product = strings.TrimSpace(in.Lot), strings.TrimSpace(in.Product)
	if in.Lot == "" || len([]rune(in.Lot)) > 60 || len([]rune(in.Product)) > 100 {
		return fault.Invalid("lot", "Give a lot with at most 60 characters and a product with at most 100.")
	}
	rooms, err := s.svc.Rooms()
	if err != nil {
		return err
	}
	for _, r := range rooms {
		if r.Active && strings.EqualFold(r.Code, strings.TrimSpace(in.Room)) {
			l, err := s.svc.StartLot(c.Actor(), false, domain.Lot{RoomID: r.ID, Code: in.Lot, Product: in.Product, From: at})
			if err != nil {
				return err
			}
			return c.JSON(201, map[string]any{"room": r.Code, "lot": l.Code, "from": stamp(l.From)})
		}
	}
	return fault.Invalid("room", "There is no room %q.", in.Room)
}

// apiLotEnd takes a lot out of a room.
func (s *server) apiLotEnd(c *web.Ctx) error {
	var in postedLot
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	at, err := timeOrNow(in.At)
	if err != nil {
		return err
	}
	id, err := s.svc.OpenLot(in.Room, strings.TrimSpace(in.Lot))
	if err != nil {
		return err
	}
	if err := s.svc.EndLot(c.Actor(), id, at); err != nil {
		return err
	}
	return c.JSON(200, map[string]any{"lot": in.Lot, "to": stamp(at)})
}
