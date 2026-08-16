# HealthBot

A private Telegram bot for tracking weight, intermittent fasting, nutrition,
medication and body measurements.

Written in Go. Food entries can be estimated from a description or a photo by an
LLM, but every estimate is reviewed by you before it counts, and the bot stays
fully usable with no model configured at all.

---

## What it does

**Weight** — log a weigh-in, see the trend and a seven-day moving average
computed over a calendar window, so a gap in weigh-ins widens the gap rather
than being smoothed away.

**Fasting** — start and stop sessions with the 16:8, 18:6 and OMAD presets or a
custom goal, with live progress. A session left open for more than 48 hours is
closed as *abandoned* and excluded from statistics: you forgot to press stop,
you did not fast for three days.

**Nutrition** — describe a meal or send a photo and get a macro estimate you can
correct inline (±10 %, exact portion, meal slot) before saving. Macros are
stored per portion, so changing the portion rescales them. Optional daily
calorie budget with a running remainder.

**Medication** — recurring prescriptions with reminders, taken/snooze/skip, and
an adherence figure that counts unanswered doses as missed rather than quietly
ignoring them.

**Body measurements** — chest, waist, hips, bicep, thigh, with 90-day deltas.

`/undo` removes your most recent entry across all trackers. Nothing is ever
physically deleted.

### Commands

| Command | Effect |
| --- | --- |
| `/start`, `/menu` | main menu |
| `/weight 75.4` | log a weigh-in |
| `/food oatmeal 60 g with a banana` | estimate a meal |
| `/fast [hours]`, `/stopfast`, `/status` | fasting |
| `/today` | today's nutrition |
| `/stats [days]` | report over a period |
| `/undo` | remove the most recent entry |
| `/limit 2200`, `/limit off` | daily calorie budget |
| `/fastgoal 16`, `/fastgoal off` | default fasting target |
| `/tz Europe/Amsterdam` | your timezone |

Everything is also reachable from the menu keyboard; sending a photo or a bare
message is treated as a meal.

---

## Design notes

A few decisions are load-bearing and worth knowing before changing anything.

**Invariants live in the database.** One active fasting session per user is a
partial unique index; non-overlapping sessions are an `EXCLUDE USING gist`
constraint (hence the `btree_gist` extension); end-after-start, the weight
range, positive portions and the source/confidence pairing are `CHECK`
constraints. The service layer does not check first and insert second — it
inserts and translates the violation. That is what makes two simultaneous taps
safe.

**Days are the user's, not the server's.** Every log table carries
`local_date DATE NOT NULL`, computed in Go from the user's timezone at insert
time, and every daily aggregate groups on it. It is not a generated column
because timezone conversion is `STABLE`, not `IMMUTABLE`.

**Deletion is logical.** Everything has `deleted_at`, and every read and index
carries `WHERE deleted_at IS NULL`. `/undo` is a soft delete, so no separate
action log is needed.

**Source and confidence are different questions.** `source` is
`llm_text | llm_vision | manual`; `llm_confidence` is `low | medium | high` and
is null for manual entries. A photo estimate can be low confidence and a text
estimate high.

**Estimates are persisted before confirmation.** An LLM estimate is written as
an unconfirmed row and only counted once you accept it. This costs one row for a
discarded estimate, and buys three things: callbacks carry a row id rather than
macros that would not fit in Telegram's 64-byte callback payload, a restart
mid-confirmation loses nothing, and `llm_raw` is kept for prompt debugging even
when you reject the numbers.

**The allowlist comes first.** It is the first middleware that inspects an
update, so nothing below it — user creation, database writes, and above all any
call that spends the OpenAI key — is reachable by a stranger. An empty allowlist
is a startup error, never "allow everyone". A separate per-user rate limiter
bounds model spend for people who *are* allowed.

**Updates are deduplicated.** The highest processed `update_id` is persisted and
used to seed the poller offset, because Telegram re-delivers unacknowledged
updates after a crash. The cursor is written before the handler runs: replaying
a meal silently corrupts the log, whereas losing an update you can retype does
not.

---

## Layout

```
cmd/bot            entry point and wiring
internal/domain    shared types; imports nothing but the standard library
internal/storage   pgx repositories and the embedded migrations
internal/service   business logic; knows nothing about Telegram
internal/handlers  the Telegram layer (telebot.v3): routing and rendering only
internal/llm       structured-output nutrition estimator
internal/scheduler cron jobs
internal/metrics   VictoriaMetrics export
```

Repository interfaces are declared by their consumers in `internal/service`, not
alongside the implementations.

---

## Running locally

Requires Go 1.25+ and a PostgreSQL 14+ with the `btree_gist` extension
available (it ships with the standard contrib packages and the official image).

```sh
docker run -d --name healthbot-pg \
  -e POSTGRES_USER=healthbot -e POSTGRES_PASSWORD=healthbot \
  -e POSTGRES_DB=healthbot -p 5432:5432 postgres:16-alpine

export BOT_TOKEN='<token from @BotFather>'
export DB_DSN='postgres://healthbot:healthbot@localhost:5432/healthbot?sslmode=disable'
export ALLOWED_TELEGRAM_IDS='<your numeric Telegram id>'
export OPENAI_API_KEY='sk-...'   # optional

go run ./cmd/bot
```

Ask [@userinfobot](https://t.me/userinfobot) for your numeric id. Without
`OPENAI_API_KEY` the bot starts and works; only estimation is unavailable.

### Migrations

Migrations are embedded with `//go:embed` and applied automatically at startup,
so the binary carries its own schema. They are incremental: `001_init` is never
edited, and each later step backfills before tightening a column.

To run them by hand:

```sh
go run github.com/golang-migrate/migrate/v4/cmd/migrate@latest \
  -path internal/storage/migrations -database "$DB_DSN" up
```

### Tests

```sh
go test -race ./...                                  # unit tests, no Docker needed
go test -tags=integration ./internal/storage/...     # needs Docker
```

The integration suite starts a real PostgreSQL through testcontainers. Each
invariant is asserted twice: the operation is rejected by the running schema,
and the same operation succeeds once its constraint is dropped inside a
rolled-back transaction — which is what proves the rule lives in the database
and not in some incidental application check.

### Lint

```sh
gofmt -l .
go vet ./...
golangci-lint run
```

---

## Configuration

All configuration comes from the environment. Secrets are never read from a file
in this repository.

### Required

| Variable | Meaning |
| --- | --- |
| `BOT_TOKEN` | Telegram bot token |
| `DB_DSN` | PostgreSQL connection string |
| `ALLOWED_TELEGRAM_IDS` | comma-separated user ids allowed to use the bot. Empty is a startup error. |

`ALLOWED_TELEGRAM_ID` (singular) is still accepted so existing deployments keep
working across the upgrade.

### Optional

| Variable | Default | Meaning |
| --- | --- | --- |
| `TZ` | `Europe/Amsterdam` | default timezone for new users; defines when their day starts |
| `HEALTHZ_PORT` | `8080` | health endpoint port |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `OPENAI_API_KEY` | — | enables estimation; without it only manual entry is offered |
| `OPENAI_BASE_URL` | — | override for an API-compatible gateway |
| `OPENAI_TEXT_MODEL` | `gpt-4o-mini` | model for text descriptions |
| `OPENAI_VISION_MODEL` | `gpt-4o` | model for photos |
| `OPENAI_TIMEOUT` | `30s` | per-attempt timeout |
| `OPENAI_MAX_RETRIES` | `3` | retries on 429 and 5xx, with exponential backoff |
| `OPENAI_MAX_IMAGE_MB` | `8` | largest photo sent to the model |
| `RATE_LIMIT_LLM_PER_HOUR` | `30` | per-user model calls per hour |
| `RATE_LIMIT_LLM_BURST` | `5` | per-user burst allowance |
| `VM_IMPORT_URL` | — | VictoriaMetrics base URL; empty disables metrics |
| `VM_USER_LABEL` | — | extra `user` label on exported series |
| `FAST_ABANDON_AFTER` | `48h` | how long a session may stay open before it is abandoned |
| `FAST_ABANDON_CRON` | `@every 15m` | when to look for stale sessions |
| `REMINDER_CRON` | `@every 1m` | how often dose reminders are evaluated |

---

## Deployment

The image is distroless and runs as non-root. The tz database is embedded in the
binary (`time/tzdata`), so local day boundaries work without zoneinfo on the
host.

```sh
docker build -t healthbot:latest .
```

Kubernetes manifests are in `k8s/`:

```sh
kubectl apply -f k8s/namespace.yaml
kubectl apply -f k8s/configmap.yaml
# Create the secret out of band; see k8s/secret.example.yaml.
kubectl apply -f k8s/deployment.yaml
```

**Run exactly one replica.** Long polling gives one bot token exactly one
consumer, and the update cursor and conversation state are single-writer. The
deployment uses the `Recreate` strategy for the same reason: a rolling update
would briefly run two pods competing for the same updates.

`/healthz` pings the database, so a pod that cannot reach PostgreSQL fails its
probe instead of reporting healthy while every write fails.

### Metrics

When `VM_IMPORT_URL` is set, the scheduler samples each user's state every five
minutes and pushes gauges to `<VM_IMPORT_URL>/api/v1/import/prometheus`. Note
this is the import endpoint, not the remote-write path.

Sampled state rather than per-action events: the series survives a restart, a
missed push loses one sample instead of permanently offsetting a counter, and
"weight now" can be graphed without a `rate()` over something that resets with
the process.

Exported series: `healthbot_weight_kg`, `healthbot_weight_ma7_kg`,
`healthbot_calories_today`, `healthbot_protein_today_g`,
`healthbot_carbs_today_g`, `healthbot_fat_today_g`,
`healthbot_calorie_limit`, `healthbot_fast_active`,
`healthbot_fast_duration_hours`, `healthbot_medication_adherence_percent`,
`healthbot_body_measurement_cm{part=...}`.

A Grafana dashboard for these is in `grafana/healthbot-dashboard.json`.

---

## Licence

MIT — see [LICENSE](LICENSE).
