// Package domain watches the environment of cleanrooms: pressure between rooms,
// humidity, temperature and airborne particles. It turns values beyond a limit
// into excursions that somebody has to assess, together with the lots that were
// in the room at that time.
package domain

import (
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/audit"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/store"
)

// Settings hold what applies to all rooms.
type Settings struct {
	store.Meta
	SoonDays int64     `json:"soon_days"` // tests and calibrations are announced this many days ahead
	KeepDays int64     `json:"keep_days"` // readings; daily figures stay
	PrunedTo time.Time `json:"pruned_to"` // readings before it are gone
}

// Class is a cleanliness class with its particle limits per m³. A limit of 0
// means that this size is not limited.
type Class struct {
	store.Meta
	Name    string  `json:"name"`
	Rest05  float64 `json:"rest_05"` // 0.5 µm and larger, at rest
	Rest5   float64 `json:"rest_5"`  // 5 µm and larger, at rest
	Oper05  float64 `json:"oper_05"` // in operation
	Oper5   float64 `json:"oper_5"`
	Source  string  `json:"source"` // document that the limits were taken from
	Active  bool    `json:"active"`
	AlertPc float64 `json:"alert_pc"` // alert limit in percent of the class limit
}

// Limit is the class limit for a particle size in an occupancy state.
func (c Class) Limit(kind, state string) float64 {
	switch {
	case kind == Fine && state == Operation:
		return c.Oper05
	case kind == Fine:
		return c.Rest05
	case kind == Coarse && state == Operation:
		return c.Oper5
	case kind == Coarse:
		return c.Rest5
	}
	return 0
}

// ISOLimit is the highest concentration of particles of size um and larger for an
// ISO class, rounded to three significant digits:
//
//	10^N × (0.1 ÷ D)^2.08
func ISOLimit(class, um float64) float64 {
	v := math.Pow(10, class) * math.Pow(0.1/um, 2.08)
	if v < 1 {
		return 0
	}
	digits := math.Pow(10, math.Floor(math.Log10(v))-2)
	if digits < 1 {
		return math.Floor(v + 0.5)
	}
	return math.Round(v/digits) * digits
}

// Occupancy states of a room.
const (
	Operation = "operation"
	Rest      = "rest"
	Shut      = "shut" // not controlled, limits do not apply
)

// StateNames are the states in words.
var StateNames = map[string]string{Operation: "In operation", Rest: "At rest", Shut: "Shut down"}

// Room is a controlled room.
type Room struct {
	store.Meta
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	ClassID   int64   `json:"class_id"`
	Area      float64 `json:"area"`      // m²
	Locations int64   `json:"locations"` // sampling locations that a classification needs
	Months    int64   `json:"months"`    // between two classifications, 0 = no reminder
	State     string  `json:"state"`
	Active    bool    `json:"active"`
}

// Label is the code with the name.
func (r Room) Label() string { return strings.TrimSpace(r.Code + " " + r.Name) }

// Change is a change of the state of a room.
type Change struct {
	store.Meta
	RoomID int64     `json:"room_id"`
	At     time.Time `json:"at"`
	State  string    `json:"state"`
	Reason string    `json:"reason"`
	By     string    `json:"by"`
}

// Kinds of measurements.
const (
	Pressure    = "pressure"
	Humidity    = "humidity"
	Temperature = "temperature"
	Fine        = "p05"
	Coarse      = "p5"
)

// Kinds are the kinds in the order of a list.
var Kinds = []string{Pressure, Humidity, Temperature, Fine, Coarse}

// KindNames are the kinds in words.
var KindNames = map[string]string{Pressure: "Pressure difference", Humidity: "Relative humidity", Temperature: "Temperature", Fine: "Particles ≥ 0.5 µm", Coarse: "Particles ≥ 5 µm"}

var units = map[string]string{Pressure: "Pa", Humidity: "%", Temperature: "°C", Fine: "/m³", Coarse: "/m³"}

// Point is a sensor or a sampling place in a room.
type Point struct {
	store.Meta
	Code       string    `json:"code"`
	RoomID     int64     `json:"room_id"`
	Kind       string    `json:"kind"`
	Place      string    `json:"place"`
	Against    int64     `json:"against"` // room on the other side of a pressure sensor, 0 = outside
	ActionLow  *float64  `json:"action_low,omitempty"`
	AlertLow   *float64  `json:"alert_low,omitempty"`
	AlertHigh  *float64  `json:"alert_high,omitempty"`
	ActionHigh *float64  `json:"action_high,omitempty"`
	Delay      int64     `json:"delay"` // minutes, for example the time to pass a door
	Gap        int64     `json:"gap"`   // minutes for which a reading is valid at most
	Sensor     string    `json:"sensor"`
	CalDue     time.Time `json:"cal_due"`
	Active     bool      `json:"active"`
}

// Particles tells whether the limits come from the class of the room.
func (p Point) Particles() bool { return p.Kind == Fine || p.Kind == Coarse }

// KindName is the kind in words.
func (p Point) KindName() string { return KindNames[p.Kind] }

// Unit is the unit of the values.
func (p Point) Unit() string { return units[p.Kind] }

// Show writes a value of the point: particles without decimals, others with up to two.
func (p Point) Show(v float64) string {
	places := 100.0
	if p.Particles() {
		places = 1
	}
	return strconv.FormatFloat(math.Round(v*places)/places, 'f', -1, 64)
}

// Limits are the four limits that apply at one moment. A nil limit does not exist.
type Limits struct{ ActionLow, AlertLow, AlertHigh, ActionHigh *float64 }

// Limits returns what applies to a point in a state. For particles, the action
// limit is that of the class.
func (p Point) Limits(c Class, state string) Limits {
	if state == Shut {
		return Limits{}
	}
	if !p.Particles() {
		return Limits{p.ActionLow, p.AlertLow, p.AlertHigh, p.ActionHigh}
	}
	var l Limits
	if v := c.Limit(p.Kind, state); v > 0 {
		l.ActionHigh = &v
		if c.AlertPc > 0 {
			a := v * c.AlertPc / 100
			l.AlertHigh = &a
		}
	}
	return l
}

// Judge returns 0 within the limits, 1 beyond an alert and 2 beyond an action limit.
func (l Limits) Judge(v float64) int64 {
	switch {
	case l.ActionLow != nil && v < *l.ActionLow, l.ActionHigh != nil && v > *l.ActionHigh:
		return 2
	case l.AlertLow != nil && v < *l.AlertLow, l.AlertHigh != nil && v > *l.AlertHigh:
		return 1
	}
	return 0
}

// Reading is a value of a point. Particle counts are kept per m³.
type Reading struct {
	store.Meta
	PointID int64     `json:"point_id"`
	At      time.Time `json:"at"`
	Value   float64   `json:"value"`
	Count   float64   `json:"count,omitempty"`  // particles in the sample
	Litres  float64   `json:"litres,omitempty"` // volume of the sample, 0 = the value was sent per m³
	By      string    `json:"by,omitempty"`     // who entered it, empty for the API
	Note    string    `json:"note,omitempty"`
	Bad     string    `json:"bad,omitempty"` // why it does not count, empty = valid
	BadBy   string    `json:"bad_by,omitempty"`
}

// Day holds the figures of a point for one local day.
type Day struct {
	store.Meta
	PointID int64   `json:"point_id"`
	Day     string  `json:"day"`    // 2006-01-02
	Hours   float64 `json:"hours"`  // controlled hours with a value
	Alert   float64 `json:"alert"`  // of these beyond the alert limit only
	Action  float64 `json:"action"` // beyond the action limit
	Sum     float64 `json:"sum"`    // sum of value × hours
	Count   int64   `json:"count"`  // values in controlled time
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
}

// Mean is the average over time, or 0 without any hours.
func (d Day) Mean() float64 { return share(d.Sum, d.Hours) }

// Status of an excursion.
const (
	Open         = "open"
	Acknowledged = "acknowledged"
	Assessed     = "assessed" // waits for the approval by a second person
	Closed       = "closed"
)

// Cause is a cause of an excursion to choose from.
type Cause struct{ Key, Name string }

// Causes to choose from.
var Causes = []Cause{
	{"door", "Door open too long"}, {"hvac", "Air handling or filter"}, {"people", "People, material or work in the room"}, {"clean", "Cleaning or disinfection"},
	{"weather", "Weather or outside air"}, {"equipment", "Equipment in the room"}, {"sensor", "Sensor or sampling"}, {"power", "Power or control system"}, {"unknown", "Not found"},
}

// Impacts are the results of the assessment.
var Impacts = []Cause{
	{"none", "No effect on products, reason below"}, {"hold", "Lots on hold until further tests"}, {"reject", "Lots must not be used"}, {"empty", "No open product in the room"},
}

func nameOf(list []Cause, key string) string {
	for _, c := range list {
		if c.Key == key {
			return c.Name
		}
	}
	return ""
}

// Excursion is a time in which a point was beyond its limits.
type Excursion struct {
	store.Meta
	PointID    int64     `json:"point_id"`
	RoomID     int64     `json:"room_id"`
	Level      int64     `json:"level"` // 1 alert limit, 2 action limit
	Low        bool      `json:"low"`   // below, not above
	Status     string    `json:"status"`
	From       time.Time `json:"from"`
	Last       time.Time `json:"last"` // end, or the latest value beyond the limit
	Ended      bool      `json:"ended"`
	Times      int64     `json:"times"`
	Worst      float64   `json:"worst"`
	Limit      float64   `json:"limit"`
	AckBy      string    `json:"ack_by"`
	AckAt      time.Time `json:"ack_at"`
	Plan       string    `json:"plan"`
	Cause      string    `json:"cause"`
	Impact     string    `json:"impact"`
	Text       string    `json:"text"`   // reason of the impact
	Action     string    `json:"action"` // what was done
	AssessBy   string    `json:"assess_by"`
	AssessAt   time.Time `json:"assess_at"`
	ApproveBy  string    `json:"approve_by"`
	ApproveAt  time.Time `json:"approve_at"`
	ReturnedBy string    `json:"returned_by"`
	Returned   string    `json:"returned"` // why the assessment was sent back
}

// No is the number shown to people.
func (e Excursion) No() string { return "E-" + strconv.FormatInt(e.ID, 10) }

// CauseName is the cause in words.
func (e Excursion) CauseName() string { return nameOf(Causes, e.Cause) }

// ImpactName is the impact in words.
func (e Excursion) ImpactName() string { return nameOf(Impacts, e.Impact) }

// Until is the end, or now if it still lasts.
func (e Excursion) Until() time.Time {
	if e.Ended {
		return e.Last
	}
	return time.Now()
}

// Length is how long it lasted so far.
func (e Excursion) Length() time.Duration { return e.Until().Sub(e.From) }

// Lot is a product that was open in a room.
type Lot struct {
	store.Meta
	RoomID   int64     `json:"room_id"`
	Code     string    `json:"code"`
	Product  string    `json:"product"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	By       string    `json:"by"`
	EndBy    string    `json:"end_by"`
	Override string    `json:"override"` // why it was started although the room was not ready
}

// Test is a classification of a room by particle counts.
type Test struct {
	store.Meta
	RoomID    int64     `json:"room_id"`
	At        time.Time `json:"at"`
	State     string    `json:"state"`
	Class     string    `json:"class"`    // name and limits at the time of the test
	Limit05   float64   `json:"limit_05"` // 0 = size not considered
	Limit5    float64   `json:"limit_5"`
	Need      int64     `json:"need"`    // locations
	Litres    float64   `json:"litres"`  // volume of each sample
	Counter   string    `json:"counter"` // instrument
	CalDue    time.Time `json:"cal_due"`
	Status    string    `json:"status"`
	Pass      bool      `json:"pass"`
	Note      string    `json:"note"`
	By        string    `json:"by"`
	DoneBy    string    `json:"done_by"` // who submitted it
	ApproveBy string    `json:"approve_by"`
	ApproveAt time.Time `json:"approve_at"`
	Reason    string    `json:"reason"` // why it was rejected
}

// Status of a test.
const (
	Draft     = "draft"
	Submitted = "submitted"
	Approved  = "approved"
	Rejected  = "rejected"
)

// No is the number shown to people.
func (t Test) No() string { return "C-" + strconv.FormatInt(t.ID, 10) }

// MinLitres is the smallest sample: enough for 20 particles at the limit of the
// largest size, at least 2 litres.
//
//	litres = 20 ÷ limit per m³ × 1000
func (t Test) MinLitres() float64 {
	limit := t.Limit05
	if t.Limit5 > 0 {
		limit = t.Limit5
	}
	if limit <= 0 {
		return 2
	}
	return max(20/limit*1000, 2)
}

// Sample is one particle count of a classification.
type Sample struct {
	store.Meta
	TestID  int64   `json:"test_id"`
	Place   string  `json:"place"`
	Count05 float64 `json:"count_05"`
	Count5  float64 `json:"count_5"`
	By      string  `json:"by"`
}

// Service holds the rules of the application.
type Service struct {
	db       *store.DB
	audit    *audit.Log
	settings *store.Table[Settings, *Settings]
	classes  *store.Table[Class, *Class]
	rooms    *store.Table[Room, *Room]
	changes  *store.Table[Change, *Change]
	points   *store.Table[Point, *Point]
	readings *store.Table[Reading, *Reading]
	days     *store.Table[Day, *Day]
	excs     *store.Table[Excursion, *Excursion]
	lots     *store.Table[Lot, *Lot]
	tests    *store.Table[Test, *Test]
	samples  *store.Table[Sample, *Sample]
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:       db,
		audit:    log,
		settings: store.NewTable[Settings](db, "settings"),
		classes:  store.NewTable[Class](db, "classes"),
		rooms:    store.NewTable[Room](db, "rooms"),
		changes:  store.NewTable[Change](db, "changes"),
		points:   store.NewTable[Point](db, "points"),
		readings: store.NewTable[Reading](db, "readings"),
		days:     store.NewTable[Day](db, "days"),
		excs:     store.NewTable[Excursion](db, "excursions"),
		lots:     store.NewTable[Lot](db, "lots"),
		tests:    store.NewTable[Test](db, "tests"),
		samples:  store.NewTable[Sample](db, "samples"),
	}
}
