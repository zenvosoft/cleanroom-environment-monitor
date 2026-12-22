// Command cleanroom-environment-monitor tracks pressure, humidity, temperature and
// particles in cleanrooms and the excursions from their limits.
package main

import (
	"log"

	"zenvosoft.com/cleanroom-environment-monitor/internal/domain"
	"zenvosoft.com/cleanroom-environment-monitor/internal/handlers"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/auth"
	"zenvosoft.com/cleanroom-environment-monitor/internal/platform/web"
	"zenvosoft.com/cleanroom-environment-monitor/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Cleanroom Environment Monitor",
		Tagline:   "Pressure, humidity, temperature and particles of every cleanroom: see at once which room has left its limits, which lots were inside, and what is still to be assessed.",
		Accent:    "#4f46a5",
		Port:      8047,
		RoleNames: map[string]string{auth.Operator: "Technician", auth.Supervisor: "Quality manager"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Excursions", Path: "/excursions", Role: auth.Viewer},
			{Label: "Rooms", Path: "/rooms", Role: auth.Viewer},
			{Label: "Measuring points", Path: "/points", Role: auth.Viewer},
			{Label: "Lots", Path: "/lots", Role: auth.Viewer},
			{Label: "Classification", Path: "/tests", Role: auth.Viewer},
			{Label: "Import", Path: "/import", Role: auth.Operator},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Classes", Path: "/classes", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	app.OnStart(svc.Start)
	return app.Run()
}
