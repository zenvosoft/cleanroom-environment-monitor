# Cleanroom Environment Monitor

Tracks the pressure difference, humidity, temperature and airborne particles of cleanrooms. It keeps every time
beyond a limit together with the lots that were in the room, and has it assessed and approved by two people.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests and by an
automated run through its pages, forms and API with test data. It has not been used with real sensors, particle
counters or data loggers, nor in production. It is not validated: if your work is regulated, validation is up to you.

## Features

- **Rooms** with a cleanliness class and an occupancy state: in operation, at rest or shut down. Particle limits follow
  the state, and hours in which a room is shut down are left out.
- **Measuring points** with alert and action limits on both sides, a delay for opened doors, and the date until which
  the calibration is valid.
- **Pressure cascade:** the differences between rooms are added up from outside to each room.
- **Excursions** with start, end, worst value, chart and the lots inside. The cause, the effect on products and what was
  done are recorded. Beyond an action limit, a second person must approve the assessment or send it back.
- **Lots** can only be started in a room that is ready: in operation, current values, valid calibrations, a valid
  classification and no unassessed action excursion. A quality manager can override this with a reason.
- **Record of a lot:** what each point measured while the lot was inside, ready to print.
- **Classification** by particle counts: checks the volume, the number of locations and the calibration of the counter,
  works out each location, and needs an approval by a second person.
- **Reports** by point and period: mean, lowest and highest value, share of time within limits, causes.
- Wrong readings can be declared wrong with a reason. They stay visible, but no longer count.
- JSON API for data loggers and production systems, CSV import, CSV export of the main lists.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later. There are no other dependencies.

    go run .

Open http://127.0.0.1:8047. On the first start, the console prints a setup code for creating the
administrator.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8047` | Address to listen on. Use `0.0.0.0:8047` to reach it from other devices and data loggers |
| `DATA_DIR` | `data` | Folder for the database. Back it up, or use "Download backup" |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |

## Set up

1. Add the cleanliness classes that you use. The application contains none. It can work out the limits of an ISO class
   from the formula of ISO 14644-1. Compare them with the edition that applies to you. For other grades, such as those
   of the EU GMP guide, Annex 1, copy the limits from the current text. Enter the source with each class.
2. Add the rooms, with the number of sampling locations that your standard asks for.
3. Add the measuring points with the limits of your own procedures. For a pressure sensor, choose the room on its other
   side.
4. Send a reading every 1 to 5 minutes, and set the time for which it is valid to 2 to 3 times that interval. For counts
   that are taken by hand, set it to the interval of the sampling plan and the delay to 0.
5. Set each room to "At rest" or "Shut down" when nobody works in it.

## Rules and formulas

- Highest particle concentration of ISO class N for size D in µm = 10^N × (0.1 ÷ D)^2.08 per m³, rounded to three digits.
- Particles per m³ = count ÷ litres × 1000. The class limit is the action limit. The alert limit is a percentage of it.
- A value that is equal to a limit is allowed.
- A reading is valid until the next one, but only for the minutes that are set. Gaps are not filled in.
- An excursion is raised when a point was beyond a limit in all readings for the delay. It ends with the first reading
  within the limits, when the room is shut down, or with the last reading before a gap.
- While nobody has assessed it, further times on the same side are added to it. An excursion beyond the alert limit that
  passes the action limit opens again. After the assessment, it is raised anew if it went on or turns out to have passed the action limit.
- A lot was affected if it was in the room at any moment of the excursion.
- Smallest sample for a classification = 20 ÷ limit per m³ of the largest size × 1000 litres, at least 2 litres. Several
  counts of a location are averaged. The room passes if no location is above a limit.
- The next classification is due the set number of months after the last approved one.
- Dew point by the Magnus formula: g = ln(humidity ÷ 100) + 17.62 t ÷ (243.12 + t), dew point = 243.12 g ÷ (17.62 − g).
- Share within limits = hours not beyond an action limit ÷ hours with a valid reading while not shut down.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Excursions | `/excursions` | Viewer |
| Rooms | `/rooms` | Viewer |
| Measuring points | `/points` | Viewer |
| Lots | `/lots` | Viewer |
| Classification | `/tests` | Viewer |
| Import | `/import` | Technician |
| Reports | `/reports` | Viewer |
| Classes | `/classes` | Viewer |
| Settings | `/settings` | Quality manager |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
| --- | --- |
| Viewer | Read everything |
| Technician | Also enter and import readings, change the occupancy, start and end lots, assess excursions, enter classifications |
| Quality manager | Also manage classes, rooms, points and settings, approve, override, declare readings wrong |
| Administrator | Also manage users, API tokens, the audit trail and backups |

Nobody can approve an excursion or a classification that they submitted themselves, not even an administrator.

## API

An administrator creates tokens under "API tokens". A program that sends data needs a technician token.

    curl -X POST http://127.0.0.1:8047/api/v1/readings -H "Authorization: Bearer TOKEN" \
      -d '{"readings":[{"point":"CR1-DP","at":"2026-12-22T06:00:00Z","value":15.2},
                       {"point":"CR1-P05","at":"2026-12-22T06:00:00Z","count":84,"litres":28.3}]}'

    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8047/api/v1/rooms?room=CR1"
    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8047/api/v1/excursions?status=all"

    curl -X POST http://127.0.0.1:8047/api/v1/lots -H "Authorization: Bearer TOKEN" \
      -d '{"room":"CR1","lot":"L-102","product":"Saline"}'
    curl -X POST http://127.0.0.1:8047/api/v1/lots/end -H "Authorization: Bearer TOKEN" \
      -d '{"room":"CR1","lot":"L-102"}'

Up to 5,000 readings in one call, all stored or none. Without `at`, the time of arrival is used. A time without a zone is
the local time of the server. Sending the same reading again does no harm. `rooms` tells whether a room is ready and
what is missing. A lot is refused if the room is not ready: the API cannot override that.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/readings` | Technician |
| GET | `/api/v1/rooms` | Viewer |
| GET | `/api/v1/excursions` | Viewer |
| POST | `/api/v1/lots` | Technician |
| POST | `/api/v1/lots/end` | Technician |
<!-- /endpoints -->

## Limits

- It does not make a cleanroom compliant with any standard or rule. There are no electronic signatures as described in
  21 CFR Part 11 or EU GMP Annex 11: approvals are recorded with the signed-in user and the time only.
- It informs. It controls no air handling, doors or alarms and must not be used as a safety function, for example to
  protect people from hazardous substances in rooms with negative pressure.
- It does not talk to sensors, particle counters or building systems itself. A gateway must send their values.
- No microbiological samples, air change rates, filter leak tests, recovery tests or airflow studies.
- The classification compares the mean of each location with the limit. It does not choose the number or the place of the
  locations, and it has no sequential sampling and no special procedure for sizes that the standard does not limit.
- Limits have no history of their own. The audit trail shows each change. The figures of a day are worked out with the
  limits that apply when a reading arrives.
- It sends no messages. Look at the dashboard, or let another system read the excursions through the API.
- Single readings of the API are not listed in the audit trail. Imports, manual readings and all other changes are.
- Readings are deleted after 90 days by default, daily figures and records stay. Export them before if you must keep them.
- One server process per data folder. The database, with all readings, is held in memory.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
