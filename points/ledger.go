// Package points implements a loyalty point ledger with FIFO redemption,
// point expiry, a full transaction history, and expiry reminders.
//
// Every earn creates a "lot" of points with its own expiry date. Redemptions
// always consume the lots that expire soonest first (FIFO by expiry), so
// customers never lose points they could have spent.
package points

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Errors returned by the ledger.
var (
	ErrInvalidAmount     = errors.New("amount must be greater than zero")
	ErrInsufficientPoint = errors.New("insufficient points")
	ErrEmptyUserID       = errors.New("user ID is required")
)

// TxType is the kind of a ledger transaction.
type TxType string

const (
	TxEarn   TxType = "EARN"
	TxRedeem TxType = "REDEEM"
	TxExpire TxType = "EXPIRE"
)

// Lot is a batch of points earned at the same time, sharing one expiry date.
type Lot struct {
	ID        int       `json:"id"`
	UserID    string    `json:"user_id"`
	Amount    int64     `json:"amount"`
	Remaining int64     `json:"remaining"`
	Source    string    `json:"source"`
	EarnedAt  time.Time `json:"earned_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Allocation records how many points a transaction took from a lot.
type Allocation struct {
	LotID     int       `json:"lot_id"`
	Amount    int64     `json:"amount"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Transaction is one entry in a user's point history.
type Transaction struct {
	ID          int          `json:"id"`
	UserID      string       `json:"user_id"`
	Type        TxType       `json:"type"`
	Amount      int64        `json:"amount"`
	Note        string       `json:"note,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	Allocations []Allocation `json:"allocations,omitempty"`
}

// Reminder tells a user that some of their points expire soon.
type Reminder struct {
	UserID    string    `json:"user_id"`
	Amount    int64     `json:"amount"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Config controls ledger behaviour.
type Config struct {
	// Validity is how long earned points stay valid.
	Validity time.Duration
	// ReminderWindow is how long before expiry a reminder is sent.
	ReminderWindow time.Duration
}

// DefaultConfig: points valid for one year, reminder 2 weeks before expiry.
var DefaultConfig = Config{
	Validity:       365 * 24 * time.Hour,
	ReminderWindow: 14 * 24 * time.Hour,
}

// Ledger is an in-memory, concurrency-safe point ledger.
type Ledger struct {
	mu       sync.Mutex
	cfg      Config
	lots     map[string][]*Lot
	history  map[string][]Transaction
	reminded map[int]bool // lot IDs that already triggered a reminder
	nextLot  int
	nextTx   int
}

// NewLedger creates an empty ledger.
func NewLedger(cfg Config) *Ledger {
	return &Ledger{
		cfg:      cfg,
		lots:     make(map[string][]*Lot),
		history:  make(map[string][]Transaction),
		reminded: make(map[int]bool),
	}
}

// Earn credits points to a user as a new lot that expires after cfg.Validity.
func (l *Ledger) Earn(userID string, amount int64, source string, now time.Time) (Transaction, error) {
	if userID == "" {
		return Transaction{}, ErrEmptyUserID
	}
	if amount <= 0 {
		return Transaction{}, ErrInvalidAmount
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.nextLot++
	lot := &Lot{
		ID:        l.nextLot,
		UserID:    userID,
		Amount:    amount,
		Remaining: amount,
		Source:    source,
		EarnedAt:  now,
		ExpiresAt: now.Add(l.cfg.Validity),
	}
	l.lots[userID] = append(l.lots[userID], lot)

	return l.record(Transaction{
		UserID:      userID,
		Type:        TxEarn,
		Amount:      amount,
		Note:        source,
		CreatedAt:   now,
		Allocations: []Allocation{{LotID: lot.ID, Amount: amount, ExpiresAt: lot.ExpiresAt}},
	}), nil
}

// Redeem spends points using FIFO: the lots that expire soonest are used first.
// The redemption is all-or-nothing: if the user does not have enough valid
// points, nothing is deducted.
func (l *Ledger) Redeem(userID string, amount int64, note string, now time.Time) (Transaction, error) {
	if userID == "" {
		return Transaction{}, ErrEmptyUserID
	}
	if amount <= 0 {
		return Transaction{}, ErrInvalidAmount
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.expireLocked(userID, now)

	usable := l.usableLotsLocked(userID, now)
	var available int64
	for _, lot := range usable {
		available += lot.Remaining
	}
	if available < amount {
		return Transaction{}, fmt.Errorf("%w: have %d, need %d", ErrInsufficientPoint, available, amount)
	}

	left := amount
	var allocs []Allocation
	for _, lot := range usable {
		if left == 0 {
			break
		}
		take := min(lot.Remaining, left)
		lot.Remaining -= take
		left -= take
		allocs = append(allocs, Allocation{LotID: lot.ID, Amount: take, ExpiresAt: lot.ExpiresAt})
	}

	return l.record(Transaction{
		UserID:      userID,
		Type:        TxRedeem,
		Amount:      amount,
		Note:        note,
		CreatedAt:   now,
		Allocations: allocs,
	}), nil
}

// ExpireAll expires every lot whose expiry date has passed, for all users.
// It is meant to be run by a scheduled job. It returns the expiry transactions
// that were created.
func (l *Ledger) ExpireAll(now time.Time) []Transaction {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []Transaction
	for _, userID := range l.sortedUsersLocked() {
		out = append(out, l.expireLocked(userID, now)...)
	}
	return out
}

// Balance returns the user's spendable (non-expired) points.
func (l *Ledger) Balance(userID string, now time.Time) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()

	var total int64
	for _, lot := range l.usableLotsLocked(userID, now) {
		total += lot.Remaining
	}
	return total
}

// Lots returns the user's lots that still have points left, soonest expiry first.
func (l *Ledger) Lots(userID string, now time.Time) []Lot {
	l.mu.Lock()
	defer l.mu.Unlock()

	usable := l.usableLotsLocked(userID, now)
	out := make([]Lot, len(usable))
	for i, lot := range usable {
		out[i] = *lot
	}
	return out
}

// History returns the user's transactions, newest first.
func (l *Ledger) History(userID string) []Transaction {
	l.mu.Lock()
	defer l.mu.Unlock()

	h := l.history[userID]
	out := make([]Transaction, len(h))
	for i := range h {
		out[len(h)-1-i] = h[i]
	}
	return out
}

// DueReminders returns one reminder per user per expiry date for points that
// expire within cfg.ReminderWindow. Each lot only triggers a reminder once,
// so the job can safely run every day.
func (l *Ledger) DueReminders(now time.Time) []Reminder {
	l.mu.Lock()
	defer l.mu.Unlock()

	deadline := now.Add(l.cfg.ReminderWindow)
	var out []Reminder
	for _, userID := range l.sortedUsersLocked() {
		// Group lots that expire on the same day into one reminder.
		byDay := map[time.Time]int64{}
		for _, lot := range l.usableLotsLocked(userID, now) {
			if l.reminded[lot.ID] || lot.ExpiresAt.After(deadline) {
				continue
			}
			day := lot.ExpiresAt.Truncate(24 * time.Hour)
			byDay[day] += lot.Remaining
			l.reminded[lot.ID] = true
		}
		days := make([]time.Time, 0, len(byDay))
		for d := range byDay {
			days = append(days, d)
		}
		sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
		for _, d := range days {
			out = append(out, Reminder{UserID: userID, Amount: byDay[d], ExpiresAt: d})
		}
	}
	return out
}

// --- internal helpers (caller must hold l.mu) ---

// usableLotsLocked returns lots with remaining points that have not expired,
// ordered FIFO: soonest expiry first, then oldest earn, then lowest ID.
func (l *Ledger) usableLotsLocked(userID string, now time.Time) []*Lot {
	var usable []*Lot
	for _, lot := range l.lots[userID] {
		if lot.Remaining > 0 && now.Before(lot.ExpiresAt) {
			usable = append(usable, lot)
		}
	}
	sort.SliceStable(usable, func(i, j int) bool {
		a, b := usable[i], usable[j]
		if !a.ExpiresAt.Equal(b.ExpiresAt) {
			return a.ExpiresAt.Before(b.ExpiresAt)
		}
		if !a.EarnedAt.Equal(b.EarnedAt) {
			return a.EarnedAt.Before(b.EarnedAt)
		}
		return a.ID < b.ID
	})
	return usable
}

// expireLocked zeroes out a user's expired lots and records one EXPIRE
// transaction per lot, so the history shows exactly what expired and when.
func (l *Ledger) expireLocked(userID string, now time.Time) []Transaction {
	var out []Transaction
	for _, lot := range l.lots[userID] {
		if lot.Remaining == 0 || now.Before(lot.ExpiresAt) {
			continue
		}
		amount := lot.Remaining
		lot.Remaining = 0
		out = append(out, l.record(Transaction{
			UserID:      userID,
			Type:        TxExpire,
			Amount:      amount,
			Note:        "points expired",
			CreatedAt:   lot.ExpiresAt,
			Allocations: []Allocation{{LotID: lot.ID, Amount: amount, ExpiresAt: lot.ExpiresAt}},
		}))
	}
	return out
}

func (l *Ledger) record(tx Transaction) Transaction {
	l.nextTx++
	tx.ID = l.nextTx
	l.history[tx.UserID] = append(l.history[tx.UserID], tx)
	return tx
}

func (l *Ledger) sortedUsersLocked() []string {
	users := make([]string, 0, len(l.lots))
	for u := range l.lots {
		users = append(users, u)
	}
	sort.Strings(users)
	return users
}
