package domain

import "time"

// Validity は、もらったポイントを使える期間。
const Validity = 365 * 24 * time.Hour

// Earned は、カードで支払った額に対してもらえるポイント。100円ごとに1ポイント。
func Earned(cashYen int64) int64 { return cashYen / 100 }

// Lot は、期限が同じポイント。
type Lot struct {
	ID        string
	Remaining int64
	ExpiresAt time.Time
}

// Wallet は、1人の使えるポイント。期限の近い順に並べる。
type Wallet []Lot

func (w Wallet) Balance() (n int64) {
	for _, l := range w {
		n += l.Remaining
	}
	return n
}

// Take は、期限の近いものから points だけ取り、どこから取ったかを返す。足りなければ、あるだけ取る。
func (w Wallet) Take(points int64) (taken []Lot) {
	for _, l := range w {
		n := min(points, l.Remaining)
		if n <= 0 {
			break
		}
		taken = append(taken, Lot{ID: l.ID, Remaining: n, ExpiresAt: l.ExpiresAt})
		points -= n
	}
	return taken
}

// Expiring は、次に期限が来るポイントと、その期限を返す。同じ日の分は合わせる。
func (w Wallet) Expiring() (points int64, at time.Time) {
	for _, l := range w {
		if points > 0 && l.ExpiresAt.Sub(at) >= 24*time.Hour {
			break
		}
		if points == 0 {
			at = l.ExpiresAt
		}
		points += l.Remaining
	}
	return points, at
}

// EntryKind は、ポイントが増減した理由。
type EntryKind string

const (
	EntryEarned    EntryKind = "earned"
	EntryUsed      EntryKind = "used"
	EntryReturned  EntryKind = "returned"
	EntryExpired   EntryKind = "expired"
	EntryCorrected EntryKind = "corrected"
)

// Entry は、ポイントの1回の増減。
type Entry struct {
	ID      string
	Buyer   string
	Kind    EntryKind
	Points  int64
	OrderID string
	At      time.Time
}

// Earning は、1つの店舗別注文でもらえるポイントのもと。
type Earning struct {
	SellerOrderID string
	OrderID       string
	Buyer         string
	Cash          int64
	Refunded      int64
	Granted       int64
	Done          bool // 渡し終えた
	Canceled      bool
}

// Due は、返金の後の額でもらえるポイントを返す。
func (e *Earning) Due() int64 {
	if e.Canceled {
		return 0
	}
	return Earned(max(0, e.Cash-e.Refunded))
}
