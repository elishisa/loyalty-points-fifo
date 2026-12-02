# loyalty-points-fifo

A small Go service for loyalty points with **FIFO redemption**, **point expiry**, a full **transaction history**, and **expiry reminders**.

It's a from-scratch demo of the kind of logic behind real loyalty apps, built with dummy data and the Go standard library only.

![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?logo=go&logoColor=white)
![Tests](https://img.shields.io/badge/tests-passing-brightgreen)

## The problem

Loyalty points usually expire, but not all at once: points earned in January expire before points earned in June. If a user redeems points, which ones should be used?

The fair answer is **FIFO by expiry**: always spend the points that expire soonest, so users don't lose points they could have used. The system also needs to:

- show users **when** their points expire and **how many** were used from each batch,
- expire leftover points automatically,
- **remind** users before their points expire (here: 2 weeks before).

## How it works

Every time a user earns points, the ledger creates a **lot** with its own expiry date.

```
Lot 1: 500 pts, expires 2027-01-31
Lot 2: 300 pts, expires 2027-03-15

Redeem 600  →  takes 500 from Lot 1, then 100 from Lot 2
Balance     →  200 (Lot 2)
```

Each redemption records exactly which lots it drew from, so the history can answer "where did my points go?"

| Feature | Behaviour |
|---|---|
| **FIFO redemption** | Lots are ordered by expiry date, then earn date. A promo lot that expires sooner is used first, even if it was earned later. |
| **All-or-nothing** | If the user doesn't have enough valid points, nothing is deducted. |
| **Expiry** | `ExpireAll` zeroes out expired lots and writes one `EXPIRE` transaction per lot. Safe to run repeatedly. |
| **Reminders** | `DueReminders` returns points expiring within 14 days, grouped by user and expiry day. Each lot is reminded only once, so a daily job never sends duplicates. |
| **Concurrency** | The ledger is mutex-protected; concurrent redeems can never overspend (covered by a race-detector test). |

## Project structure

```
points/       Core ledger: lots, FIFO redeem, expiry, reminders (+ tests)
api/          JSON HTTP API on top of the ledger (+ tests)
cmd/server/   Entry point
```

## Run it

```bash
go run ./cmd/server          # listens on :8080 (override with PORT)
go test -race -cover ./...   # run all tests
```

## API

| Method | Path | Body | Description |
|---|---|---|---|
| `POST` | `/users/{id}/earn` | `{"amount": 500, "note": "signup bonus"}` | Add a new lot of points |
| `POST` | `/users/{id}/redeem` | `{"amount": 200, "note": "voucher"}` | Spend points (FIFO) |
| `GET` | `/users/{id}/balance` | – | Spendable balance and remaining lots |
| `GET` | `/users/{id}/history` | – | Transactions, newest first |
| `POST` | `/jobs/expire` | – | Expire overdue points (run on a schedule) |
| `POST` | `/jobs/reminders` | – | Get due expiry reminders (run daily) |

### Example

```bash
curl -X POST localhost:8080/users/alice/earn   -d '{"amount":500,"note":"signup bonus"}'
curl -X POST localhost:8080/users/alice/earn   -d '{"amount":300,"note":"purchase"}'
curl -X POST localhost:8080/users/alice/redeem -d '{"amount":600,"note":"voucher"}'
```

The redeem response shows FIFO in action:

```json
{
  "type": "REDEEM",
  "amount": 600,
  "allocations": [
    { "lot_id": 1, "amount": 500 },
    { "lot_id": 2, "amount": 100 }
  ]
}
```

Errors return a JSON body: `400` for invalid input, `422` for insufficient points.

## Design notes

- **In-memory by design.** Storage is kept out of the way so the logic is easy to read. In production, lots and transactions would live in a database, and redeem would run in a transaction with row locks (`SELECT ... FOR UPDATE`) on the user's lots.
- **Injectable clock.** All methods take `now`, so expiry and reminders are tested deterministically without waiting for real time to pass.
- **Expiry is recorded per lot**, with the lot's expiry date as the timestamp, so history stays accurate even if the expire job runs late.

## License

MIT
