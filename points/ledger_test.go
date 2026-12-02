package points

import (
	"errors"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

func day(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

func newTestLedger() *Ledger {
	return NewLedger(Config{Validity: day(30), ReminderWindow: day(14)})
}

func mustEarn(t *testing.T, l *Ledger, user string, amt int64, at time.Time) {
	t.Helper()
	if _, err := l.Earn(user, amt, "test", at); err != nil {
		t.Fatalf("earn: %v", err)
	}
}

func TestRedeemUsesOldestPointsFirst(t *testing.T) {
	l := newTestLedger()
	mustEarn(t, l, "u1", 100, t0)             // expires day 30
	mustEarn(t, l, "u1", 200, t0.Add(day(5))) // expires day 35

	tx, err := l.Redeem("u1", 150, "voucher", t0.Add(day(10)))
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}

	if len(tx.Allocations) != 2 {
		t.Fatalf("want 2 allocations, got %d", len(tx.Allocations))
	}
	if tx.Allocations[0].LotID != 1 || tx.Allocations[0].Amount != 100 {
		t.Errorf("first allocation should drain lot 1 fully, got %+v", tx.Allocations[0])
	}
	if tx.Allocations[1].LotID != 2 || tx.Allocations[1].Amount != 50 {
		t.Errorf("second allocation should take 50 from lot 2, got %+v", tx.Allocations[1])
	}
	if got := l.Balance("u1", t0.Add(day(10))); got != 150 {
		t.Errorf("balance: want 150, got %d", got)
	}
}

func TestRedeemOrdersByExpiryNotInsertOrder(t *testing.T) {
	// A lot earned later can still expire sooner (e.g. a promo with short validity).
	l := NewLedger(Config{Validity: day(30), ReminderWindow: day(14)})
	mustEarn(t, l, "u1", 100, t0) // expires day 30

	l.cfg.Validity = day(7)
	mustEarn(t, l, "u1", 50, t0.Add(day(1))) // expires day 8, sooner

	tx, err := l.Redeem("u1", 60, "", t0.Add(day(2)))
	if err != nil {
		t.Fatal(err)
	}
	if tx.Allocations[0].LotID != 2 || tx.Allocations[0].Amount != 50 {
		t.Errorf("should use the soonest-expiring lot first, got %+v", tx.Allocations)
	}
}

func TestRedeemIsAllOrNothing(t *testing.T) {
	l := newTestLedger()
	mustEarn(t, l, "u1", 100, t0)

	_, err := l.Redeem("u1", 101, "", t0.Add(day(1)))
	if !errors.Is(err, ErrInsufficientPoint) {
		t.Fatalf("want ErrInsufficientPoint, got %v", err)
	}
	if got := l.Balance("u1", t0.Add(day(1))); got != 100 {
		t.Errorf("failed redeem must not change balance, got %d", got)
	}
}

func TestExpiredPointsCannotBeRedeemed(t *testing.T) {
	l := newTestLedger()
	mustEarn(t, l, "u1", 100, t0)
	mustEarn(t, l, "u1", 40, t0.Add(day(20)))

	at := t0.Add(day(31)) // first lot expired
	if got := l.Balance("u1", at); got != 40 {
		t.Fatalf("balance after expiry: want 40, got %d", got)
	}
	if _, err := l.Redeem("u1", 50, "", at); !errors.Is(err, ErrInsufficientPoint) {
		t.Fatalf("want ErrInsufficientPoint, got %v", err)
	}
}

func TestExpireAllRecordsHistory(t *testing.T) {
	l := newTestLedger()
	mustEarn(t, l, "u1", 100, t0)
	if _, err := l.Redeem("u1", 30, "", t0.Add(day(1))); err != nil {
		t.Fatal(err)
	}

	txs := l.ExpireAll(t0.Add(day(30)))
	if len(txs) != 1 || txs[0].Type != TxExpire || txs[0].Amount != 70 {
		t.Fatalf("want one EXPIRE of 70, got %+v", txs)
	}

	// Running it again must not expire the same points twice.
	if again := l.ExpireAll(t0.Add(day(31))); len(again) != 0 {
		t.Fatalf("expire should be idempotent, got %+v", again)
	}

	h := l.History("u1")
	if len(h) != 3 || h[0].Type != TxExpire || h[1].Type != TxRedeem || h[2].Type != TxEarn {
		t.Errorf("history should be EXPIRE, REDEEM, EARN (newest first), got %+v", h)
	}
}

func TestRemindersTwoWeeksBeforeExpiry(t *testing.T) {
	l := newTestLedger()
	mustEarn(t, l, "u1", 100, t0)             // expires day 30
	mustEarn(t, l, "u1", 25, t0.Add(day(2)))  // expires day 32
	mustEarn(t, l, "u2", 80, t0.Add(day(10))) // expires day 40

	// Day 15: 15 days before the first expiry, so nothing is due yet.
	if r := l.DueReminders(t0.Add(day(15))); len(r) != 0 {
		t.Fatalf("day 15: want no reminders, got %+v", r)
	}

	// Day 16: exactly 14 days before u1's first lot expires.
	r := l.DueReminders(t0.Add(day(16)))
	if len(r) != 1 || r[0].UserID != "u1" || r[0].Amount != 100 {
		t.Fatalf("day 16: want one reminder for u1/100, got %+v", r)
	}

	// Day 18: same lot must not be reminded again, but u1's second lot is now due.
	r = l.DueReminders(t0.Add(day(18)))
	if len(r) != 1 || r[0].Amount != 25 {
		t.Fatalf("day 18: want one reminder for 25, got %+v", r)
	}

	// Fully spent lots do not trigger reminders.
	if _, err := l.Redeem("u2", 80, "", t0.Add(day(20))); err != nil {
		t.Fatal(err)
	}
	if r = l.DueReminders(t0.Add(day(27))); len(r) != 0 {
		t.Fatalf("spent lot should not be reminded, got %+v", r)
	}
}

func TestValidation(t *testing.T) {
	l := newTestLedger()
	if _, err := l.Earn("", 10, "", t0); !errors.Is(err, ErrEmptyUserID) {
		t.Errorf("want ErrEmptyUserID, got %v", err)
	}
	if _, err := l.Earn("u1", 0, "", t0); !errors.Is(err, ErrInvalidAmount) {
		t.Errorf("want ErrInvalidAmount, got %v", err)
	}
	if _, err := l.Redeem("u1", -5, "", t0); !errors.Is(err, ErrInvalidAmount) {
		t.Errorf("want ErrInvalidAmount, got %v", err)
	}
}

func TestConcurrentRedeemNeverOverspends(t *testing.T) {
	l := newTestLedger()
	mustEarn(t, l, "u1", 1000, t0)

	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.Redeem("u1", 30, "", t0.Add(day(1))); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if ok != 33 { // 33 * 30 = 990 <= 1000
		t.Errorf("want 33 successful redeems, got %d", ok)
	}
	if got := l.Balance("u1", t0.Add(day(1))); got != 10 {
		t.Errorf("want 10 points left, got %d", got)
	}
}
