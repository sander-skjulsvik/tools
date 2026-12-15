# printer-maintenance

Keeps an inkjet printer's nozzles from drying out by printing a small, low-ink test page on a schedule. After each page it reports whether the page printed, the printer's state and its ink levels: always to the log, and to Discord and/or by email when set up.

Written for the Epson EcoTank ET-8500 and ET-8550. It should work with any printer that supports IPP Everywhere or AirPrint and accepts JPEG.

- **No CUPS, no driver.** It talks IPP straight to the printer, over TLS (`ipps://`) with the printer's certificate pinned, or plain `ipp://`: `Get-Printer-Attributes`, `Print-Job` with a JPEG, then `Get-Job-Attributes` until the job ends.
- **It reports real outcomes.** It waits for the job to finish instead of trusting that the printer accepted it. A job that hasn't finished after `JOB_TIMEOUT` (an empty paper tray, for example) is canceled and reported as failed, so stuck pages don't pile up from week to week.
- **It fails loudly.** Bad configuration stops it at start. A failed print or a failed notification gives a non-zero exit, after the report has been logged and sent wherever possible (one channel failing doesn't stop the other).

The page has a band of thin lines in each of cyan, magenta, yellow, black, red, green and blue, a grey ramp for the grey and photo black inks, and small swatches. It fills the top 60% of the page with thin lines rather than solid fills, so it uses little ink. A white streak across a band means a blocked nozzle; then run a head cleaning from the printer's menu. To see the page without printing it:

```bash
go run ./printer-maintenance page -o page.jpg
```

## Encryption

Recent Epsons refuse plain IPP: they answer `426 Upgrade Required`, and the tool says to use `ipps://`. Printers serve a self-signed certificate, which no CA can vouch for, so instead of skipping the check the tool **pins** it:

```bash
PRINTER_URI=ipps://192.168.1.20/ipp/print printer-maintenance fingerprint
# certificate: CN=EPSONxxxxxx,O=SEIKO EPSON CORP.
# PRINTER_TLS_SHA256=AB:CD:...
```

Check the fingerprint against the printer's own Web Config page if you want to be sure, then set `PRINTER_TLS_SHA256`. If the printer ever makes itself a new certificate (after a factory reset, say), runs fail with an error naming the new fingerprint.

Epson reports inks by code: `MB` (matte black, pigment), `PB` (photo black), `C`, `M`, `Y`, `GY` (grey) on the ET-8550.

## Commands

| Command | What it does |
|---|---|
| `run` | Print the page once and report. For a Kubernetes CronJob or cron. The image's default |
| `daemon` | Stay running and `run` on `SCHEDULE`. For docker compose |
| `status [-notify]` | Report state, ink levels and whether the printer accepts JPEG, without printing; `-notify` also sends it to Discord/email |
| `fingerprint` | Show an `ipps://` printer's certificate fingerprint, for `PRINTER_TLS_SHA256` |
| `page [-o file] [-paper A4] [-title name]` | Write the page to a JPEG without a printer |

## Configuration

Environment variables only, so the same image works with an `.env` file or a Kubernetes Secret.

| Variable | Default | |
|---|---|---|
| `PRINTER_URI` | required | `ipps://<printer-ip>/ipp/print` (or `ipp://` if the printer allows it unencrypted). Port 631 unless given |
| `PRINTER_TLS_SHA256` | required with `ipps://` | The printer's certificate fingerprint, from `fingerprint`. Only that certificate is trusted |
| `PRINTER_LABEL` | `printer-make-and-model` | Name on the page and in reports |
| `PAPER_SIZE` | `A4` | `A4` or `Letter` |
| `PRINT_QUALITY` | `normal` | `draft`, `normal` or `high` |
| `INK_LOW_PERCENT` | `25` | Inks at or below this are flagged |
| `JOB_TIMEOUT` | `5m` | How long to wait for the page before canceling it |
| `SCHEDULE` | `0 9 * * 1` | `daemon` only. Cron format, in the time zone set by `TZ` |
| `STATE_FILE` | none | `daemon` only. Where the last run time is kept, so a run missed while the machine was off happens at the next start |
| `TZ` | UTC | Time zone, e.g. `Europe/Berlin` |
| `LOG_FORMAT` | `text` | `json` for log collectors such as Loki |
| `NOTIFY_ON` | `always` | `problems` sends to Discord/email only on a failure, low ink or a printer alert |
| `DISCORD_WEBHOOK_URL` | none | Post the report to a Discord channel (*Edit Channel → Integrations → Webhooks*). It is a secret: anyone with it can post to the channel. Mentions are disabled |
| `SMTP_HOST` | none | Set it to email the report; then `MAIL_FROM` and `MAIL_TO` are required |
| `SMTP_PORT` | `587` | 587 uses STARTTLS, 465 implicit TLS. Mail is never sent without TLS |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | none | For Gmail, an app password |
| `MAIL_FROM`, `MAIL_TO` | none | `MAIL_TO` is comma-separated |

Give the printer a fixed IP (a DHCP reservation in the router). Discovery over mDNS doesn't reach into containers.

## Logs

Each run writes a `printer report` line, then one `ink level` line per ink whose level the printer knows. With `LOG_FORMAT=json`:

```json
{"level":"INFO","msg":"printer report","printer":"EPSON ET-8550 Series","severity":"warning","printing":true,"printed":true,"error":"","job_id":42,"low_inks":["Cyan"],...}
{"level":"INFO","msg":"ink level","printer":"EPSON ET-8550 Series","ink":"Cyan","percent":20,"low":true}
```

`severity` is `ok`, `warning` (low ink or a printer alert) or `error` (the run failed). The ink lines exist so a log store can graph them; Loki's `json` parser skips arrays such as `inks`. In Loki:

```logql
max by (ink) (max_over_time({namespace="printer-maintenance"} | json | msg="ink level" | unwrap percent [1d]))
```

## Docker compose

The [`compose/`](compose/) folder is a complete setup:

```bash
cp compose/.env.example compose/.env   # then fill in the printer IP and email
docker compose -f compose/compose.yaml up -d
docker compose -f compose/compose.yaml logs -f
```

Try it once before leaving it to the schedule:

```bash
docker compose -f compose/compose.yaml run --rm printer-maintenance status
docker compose -f compose/compose.yaml run --rm printer-maintenance run
```

## Kubernetes

Run `run` from a CronJob with `restartPolicy: Never`, `concurrencyPolicy: Forbid` and `backoffLimit: 0` (a retry would print a second page). Put `DISCORD_WEBHOOK_URL` and/or the SMTP settings in a Secret loaded with `envFrom`, set `LOG_FORMAT=json`, and allow egress to the printer on TCP 631, plus 443 for Discord or the SMTP port for email.

## Image

`ghcr.io/sander-skjulsvik/tools/printer-maintenance`, for `linux/amd64`, `linux/arm64` and `linux/arm/v7`. It runs from scratch as user 65532. Build locally with `make printer-maintenance-image`.
