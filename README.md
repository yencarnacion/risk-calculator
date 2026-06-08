# Risk Calculator

Fast offline-first day-trading risk calculator served by Go.

## Run

```bash
go run .                 # serves using config.yaml
go run . -config alt.yaml
go run . -port 9092      # overrides config.yaml and PORT
PORT=9092 go run .       # overrides config.yaml
```

Press `Ctrl-C` to stop.

## iOS Offline Install

iOS requires the app to be installed from an HTTPS URL for offline Home Screen launch. A local `http://192.168...:9091` server can open the app, but iOS will not keep it available after that server is offline.

This repo deploys the static app in `web/` to GitHub Pages. After the Pages workflow finishes, open:

```text
https://yencarnacion.github.io/risk-calculator/
```

Then use Safari's **Add to Home Screen**. Open the installed app once while online so the offline cache is created.

## Config

Defaults live in `config.yaml`:

```yaml
server:
  port: 9091
  data_dir: data

defaults:
  daily_stop: 3000.00

formulas:
  risk_percents:
    "A+": 0.8000
    A: 0.3000
    B: 0.1500
    C: 0.0500
```

## Data

Server-side user settings live in `data/settings.json` and are initialized from `config.yaml`.

Synced trades are stored per day as CSV:

```text
data/trades/YYYY-MM-DD.csv
```

The browser keeps an offline local log and syncs it whenever the Go server is reachable.
