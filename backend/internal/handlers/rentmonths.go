package handlers

import (
	"sort"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// Which month did this rent pay for? (Dec 2026.)
//
// Insights used to count rent in the month it arrived. November's rent paid on
// 2 December read as November short and December over 100%, and an advance
// for January read as December's rent. The owner reads a month the way the
// paper notebook does: a box per tenant per month, ticked off oldest first.
// So a month's "paid" is how much of ITS rent has been paid, whenever the
// money arrived, and a past month fills in when late money comes.
//
// allocateRent is that notebook. Each stay's rent credits, in the order they
// came, fill its rent cycles from the oldest unpaid one. The month a cycle
// belongs to is the month it begins in, the same rule that puts it in a
// month's Expected (billedCycles), so a month's paid can be read against its
// expected.
//
// Money by the day it arrived is a different question, and it stays where it
// was: Insights → All money (loadMoneyByMonth).

// rentCredit is something that pays rent: a rent payment, or the part of a
// held deposit a settlement put against rent owed.
type rentCredit struct {
	On          time.Time
	Amount      int64
	Kind        string // "rent" | "deposit_to_rent"
	PaymentID   int64  // 0 for a settlement
	PaymentType *string
}

// rentPiece is the part of one credit that paid one cycle. A ₹10,000 payment
// that cleared November and paid December is two pieces.
type rentPiece struct {
	StayID      int64
	PaymentID   int64 // 0 for rent a deposit paid off
	PaidOn      time.Time
	Kind        string
	Amount      int64
	Of          int64 // the whole credit, when the piece is part of it
	PaymentType *string
	Month       string // "2006-01": the month the cycle it paid begins in
	CycleStart  time.Time
	RoomID      int64 // the room they were in when the cycle began
}

// rentCycle is one cycle's rent after waivers: what there is to pay.
type rentCycle struct {
	Start time.Time
	Month string
	Rent  int64
	LetGo []letGoPiece // what waivers took off Rent
}

// rentWaiver is rent the owner let go (waivers.go). Month is the month it
// starts coming off; applyWaivers says where the rest of a big one goes.
type rentWaiver struct {
	On     time.Time
	Amount int64
	Month  string // "2006-01"
}

// letGoPiece is the part of one waiver that came off one cycle.
type letGoPiece struct {
	StayID int64
	On     time.Time
	Amount int64
}

// ledgerStay is everything allocateRent needs about one stay.
type ledgerStay struct {
	insightStay
	Credits []rentCredit
	// AdvanceReturned is rent paid ahead and handed back at the settlement.
	AdvanceReturned int64
	Waived          []rentWaiver
}

// maxAheadCycles bounds how far ahead an advance is spread, so a zero-rent
// stay or a typo cannot loop for ever. Paying 400 days of a daily rent ahead
// is not a thing anyone does.
const maxAheadCycles = 400

// roomOn is the room a stay was in on day d: the room the next move after d
// left, or the room they are in now. The same rule as roomSpans.
func roomOn(s insightStay, d time.Time) int64 {
	for _, m := range s.Moves {
		if dateOnly(m.On).After(d) {
			return m.FromRoom
		}
	}
	return s.RoomID
}

// applyWaivers takes what was let go off the cycles it was owed for: its own
// month first, then the months after it, oldest first, then the months before
// it, latest first. A tenant still here is let off from their oldest unpaid
// month on. A leaver's is dated the month they left, so it reaches back, and
// since rent paid fills the oldest month first, those are the unpaid ones.
// Two months owed and let go come off both, never both off one.
func applyWaivers(stayID int64, cycles []rentCycle, waivers []rentWaiver) {
	for _, w := range waivers {
		left := w.Amount
		take := func(i int) {
			amount := min(left, cycles[i].Rent)
			if amount <= 0 {
				return
			}
			cycles[i].Rent -= amount
			cycles[i].LetGo = append(cycles[i].LetGo, letGoPiece{StayID: stayID, On: dateOnly(w.On), Amount: amount})
			left -= amount
		}
		for i := len(cycles) - 1; i >= 0; i-- {
			if cycles[i].Month == w.Month {
				take(i)
			}
		}
		for i := range cycles {
			if cycles[i].Month > w.Month {
				take(i)
			}
		}
		for i := len(cycles) - 1; i >= 0; i-- {
			if cycles[i].Month < w.Month {
				take(i)
			}
		}
	}
}

// waiversOnRent leaves out the part of a leaver's waivers that was never
// rent. notRent is how much of their settlement's shortfall was something
// else (shortfallBesidesRent), and letting that go must not lower a month's
// expected rent. Anything they pay goes to rent first, so it comes off here
// first.
//
// paidAnyway is rent they paid after all of it was let go. Their months take
// that much back, or money that did come would count as no month's rent.
func waiversOnRent(waivers []rentWaiver, notRent, paidAnyway int64) []rentWaiver {
	notRent += paidAnyway
	var out []rentWaiver
	for _, w := range waivers {
		skip := min(notRent, w.Amount)
		notRent -= skip
		w.Amount -= skip
		if w.Amount > 0 {
			out = append(out, w)
		}
	}
	return out
}

// allocateRent ticks off one stay's rent, oldest cycle first, with what had
// arrived by today. It returns the pieces, the cycles billed by today with
// their rent after waivers, and what was paid beyond every cycle the stay
// will ever have (an ended stay's credit left over).
func allocateRent(s ledgerStay, today time.Time) (pieces []rentPiece, billed []rentCycle, overflow int64) {
	start := dateOnly(s.StartDate)
	sched := s.Schedule
	if len(sched) == 0 {
		sched = flatSchedule(start, s.RentAmount)
	}
	cycleAt := func(n int) rentCycle {
		d := cycleStart(start, n, s.RentCycle)
		return rentCycle{Start: d, Month: d.Format("2006-01"), Rent: sched.at(d)}
	}

	// The cycles billed so far. An ended stay has no more; an open one goes
	// on, and an advance fills the cycles to come (added as needed below).
	ended := s.EndDate != nil
	billedNow := billedCycles(s.insightStay, today)
	if ended {
		billedNow = endedCycles(s.StartDate, *s.EndDate, s.RentCycle, s.Booking)
	}
	cycles := make([]rentCycle, 0, billedNow+1)
	for n := 1; n <= billedNow; n++ {
		cycles = append(cycles, cycleAt(n))
	}

	// Expected already leaves out what was let go.
	applyWaivers(s.StayID, cycles, s.Waived)
	billed = append(billed, cycles...)

	credits := append([]rentCredit(nil), s.Credits...)
	sort.SliceStable(credits, func(i, j int) bool {
		if !credits[i].On.Equal(credits[j].On) {
			return credits[i].On.Before(credits[j].On)
		}
		return credits[i].PaymentID < credits[j].PaymentID
	})

	at, paidIn := 0, int64(0) // the oldest cycle not yet full, and how much of it is paid
	for _, c := range credits {
		if dateOnly(c.On).After(today) {
			continue // dated tomorrow: not arrived yet
		}
		left := c.Amount
		for left > 0 {
			if at == len(cycles) {
				if ended || len(cycles) >= billedNow+maxAheadCycles {
					break
				}
				cycles = append(cycles, cycleAt(len(cycles)+1))
			}
			room := cycles[at].Rent - paidIn
			if room <= 0 {
				at, paidIn = at+1, 0
				continue
			}
			take := min(left, room)
			p := rentPiece{
				StayID: s.StayID, PaymentID: c.PaymentID, PaidOn: dateOnly(c.On), Kind: c.Kind, Amount: take,
				PaymentType: c.PaymentType, Month: cycles[at].Month, CycleStart: cycles[at].Start,
				RoomID: roomOn(s.insightStay, cycles[at].Start),
			}
			if take < c.Amount {
				p.Of = c.Amount
			}
			pieces = append(pieces, p)
			left -= take
			paidIn += take
		}
		overflow += left
	}

	// Rent paid ahead and handed back comes out of what was paid beyond the
	// stay, then off the latest months it had paid.
	back := s.AdvanceReturned
	if take := min(back, overflow); take > 0 {
		overflow -= take
		back -= take
	}
	for i := len(pieces) - 1; i >= 0 && back > 0; i-- {
		take := min(back, pieces[i].Amount)
		pieces[i].Amount -= take
		back -= take
	}
	kept := pieces[:0]
	for _, p := range pieces {
		if p.Amount > 0 {
			kept = append(kept, p)
		}
	}
	return kept, billed, overflow
}

// rentLedger is every stay of one owner, ticked off.
type rentLedger struct {
	Stays  []insightStay
	Pieces []rentPiece
	Billed []rentCycle // cycles billed by today, all stays, rent after waivers
	names  map[int64]stayNames
}

// stayNames is what a month's list says about whose rent a line was.
type stayNames struct {
	TenantID   int64   `db:"tenant_id"`
	TenantName string  `db:"tenant_name"`
	RoomName   *string `db:"room_name"`
	BedName    *string `db:"bed_name"`
}

// paidFor is rent paid toward each month's rent, keyed "2006-01".
func (l rentLedger) paidFor() map[string]int64 {
	out := map[string]int64{}
	for _, p := range l.Pieces {
		out[p.Month] += p.Amount
	}
	return out
}

// letGoFor is rent let go off each month's rent, keyed "2006-01". Insights and
// the dashboard take it off that month's expected rent.
func (l rentLedger) letGoFor() map[string]int64 {
	out := map[string]int64{}
	for _, c := range l.Billed {
		for _, p := range c.LetGo {
			out[c.Month] += p.Amount
		}
	}
	return out
}

// paidShare is the rent billed in [from, today] and how much of it is paid,
// the % on Insights' tile. Stay by stay, so one tenant's advance can never
// make up for another's debt.
func (l rentLedger) paidShare(from, today time.Time) (billed, paid int64) {
	for _, c := range l.Billed {
		if !c.Start.Before(from) && !c.Start.After(today) {
			billed += c.Rent
		}
	}
	for _, p := range l.Pieces {
		if !p.CycleStart.Before(from) && !p.CycleStart.After(today) {
			paid += p.Amount
		}
	}
	return billed, paid
}

// paidByRoom is rent paid toward the months in [from, to), by the room the
// tenant was in when each month's rent fell due. Room 0 is a booking.
func (l rentLedger) paidByRoom(from, to time.Time) map[int64]int64 {
	out := map[int64]int64{}
	for _, p := range l.Pieces {
		if !p.CycleStart.Before(from) && p.CycleStart.Before(to) {
			out[p.RoomID] += p.Amount
		}
	}
	return out
}

// beyond is rent already paid for months after `month`, and the last month it
// reaches: "+₹7,000 paid ahead for Jan".
func (l rentLedger) beyond(month string) (paise int64, until string) {
	for _, p := range l.Pieces {
		if p.Month > month {
			paise += p.Amount
			if p.Month > until {
				until = p.Month
			}
		}
	}
	return paise, until
}

// otherMonths is rent that arrived in [from, today] for months other than
// `month`, split into late (earlier months) and ahead (later ones), each with
// the span of months it paid. Payments only: rent a deposit paid off at
// move-out is not money that came in.
type otherMonths struct {
	LatePaise  int64  `json:"late_paise"`
	LateFrom   string `json:"late_from,omitempty"`
	LateTo     string `json:"late_to,omitempty"`
	AheadPaise int64  `json:"ahead_paise"`
	AheadFrom  string `json:"ahead_from,omitempty"`
	AheadTo    string `json:"ahead_to,omitempty"`
}

func (l rentLedger) otherMonths(month string, from, today time.Time) otherMonths {
	var o otherMonths
	for _, p := range l.Pieces {
		if p.Kind == "rent" && !p.PaidOn.Before(from) && !p.PaidOn.After(today) {
			o.add(month, p)
		}
	}
	return o
}

// otherMonthsByPayment is the same split for each payment that arrived in
// [from, to], keyed by payment id: what a line of All money says it was for.
// A payment wholly for `month` is absent.
func (l rentLedger) otherMonthsByPayment(month string, from, to time.Time) map[int64]otherMonths {
	out := map[int64]otherMonths{}
	for _, p := range l.Pieces {
		if p.Kind != "rent" || p.Month == month || p.PaidOn.Before(from) || p.PaidOn.After(to) {
			continue
		}
		o := out[p.PaymentID]
		o.add(month, p)
		out[p.PaymentID] = o
	}
	return out
}

// add counts a piece that paid a month other than `month`.
func (o *otherMonths) add(month string, p rentPiece) {
	span := func(lo, hi *string) {
		if *lo == "" || p.Month < *lo {
			*lo = p.Month
		}
		if p.Month > *hi {
			*hi = p.Month
		}
	}
	switch {
	case p.Month < month:
		o.LatePaise += p.Amount
		span(&o.LateFrom, &o.LateTo)
	case p.Month > month:
		o.AheadPaise += p.Amount
		span(&o.AheadFrom, &o.AheadTo)
	}
}

// monthEntries is one month's rent, line by line: every piece that paid it,
// dated the day the money came, and what was let go off it, dated that day.
func (l rentLedger) monthEntries(month string) []MoneyEntry {
	var out []MoneyEntry
	for _, p := range l.Pieces {
		if p.Month != month {
			continue
		}
		n := l.names[p.StayID]
		out = append(out, MoneyEntry{
			Date: p.PaidOn.Format("2006-01-02"), Kind: p.Kind, AmountPaise: p.Amount,
			OfPaise: p.Of, PaymentType: p.PaymentType, StayID: p.StayID,
			TenantID: n.TenantID, TenantName: n.TenantName, RoomName: n.RoomName, BedName: n.BedName,
		})
	}
	for _, c := range l.Billed {
		if c.Month != month {
			continue
		}
		for _, p := range c.LetGo {
			n := l.names[p.StayID]
			out = append(out, MoneyEntry{
				Date: p.On.Format("2006-01-02"), Kind: "waived", AmountPaise: p.Amount, StayID: p.StayID,
				TenantID: n.TenantID, TenantName: n.TenantName, RoomName: n.RoomName, BedName: n.BedName,
			})
		}
	}
	return out
}

// loadRentLedger ticks off every stay the owner has ever had, with what had
// arrived by today. Insights, its month lists and the dashboard all read
// this, so none of them can disagree about which month rent paid for.
func loadRentLedger(db *sqlx.DB, ownerID int64, today time.Time) (*rentLedger, error) {
	today = dateOnly(today)
	var rows []struct {
		insightStay
		stayNames
	}
	// Every stay, ended ones included: rent paid late for a month long gone
	// still fills that month. LEFT JOIN because a bed-less stay still bills.
	if err := db.Select(&rows, `
		SELECT s.id AS stay_id, COALESCE(r.id, 0) AS room_id,
		       s.rent_amount, s.rent_cycle, s.start_date, s.end_date,
		       s.expected_end_date, s.bed_id IS NULL AS booking,
		       t.id AS tenant_id, t.name AS tenant_name, r.name AS room_name, b.name AS bed_name
		FROM stays s
		JOIN tenants t   ON t.id = s.tenant_id
		LEFT JOIN beds b ON b.id = s.bed_id
		LEFT JOIN rooms r ON r.id = b.room_id
		WHERE t.owner_id = $1
		ORDER BY s.id
	`, ownerID); err != nil {
		return nil, err
	}
	l := &rentLedger{Stays: make([]insightStay, len(rows)), names: make(map[int64]stayNames, len(rows))}
	ids := make([]int64, len(rows))
	index := make(map[int64]int, len(rows))
	for i, r := range rows {
		l.Stays[i] = r.insightStay
		l.names[r.StayID] = r.stayNames
		ids[i] = r.StayID
		index[r.StayID] = i
	}

	schedules, err := rentSchedules(db, ids)
	if err != nil {
		return nil, err
	}
	var moves []struct {
		StayID   int64     `db:"stay_id"`
		On       time.Time `db:"moved_on"`
		FromRoom int64     `db:"from_room"`
	}
	if err := db.Select(&moves, `
		SELECT m.stay_id, m.moved_on, COALESCE(b.room_id, 0) AS from_room
		FROM stay_moves m
		LEFT JOIN beds b ON b.id = m.from_bed_id
		WHERE m.stay_id = ANY($1)
		ORDER BY m.stay_id, m.moved_on, m.id
	`, pq.Array(ids)); err != nil {
		return nil, err
	}
	for i := range l.Stays {
		l.Stays[i].Schedule = schedules[l.Stays[i].StayID]
	}
	for _, m := range moves {
		if i, ok := index[m.StayID]; ok {
			l.Stays[i].Moves = append(l.Stays[i].Moves, roomMove{On: m.On, FromRoom: m.FromRoom})
		}
	}

	ledger := make([]ledgerStay, len(l.Stays))
	for i, s := range l.Stays {
		ledger[i] = ledgerStay{insightStay: s}
	}

	var payments []struct {
		ID          int64     `db:"id"`
		StayID      int64     `db:"stay_id"`
		On          time.Time `db:"payment_date"`
		Amount      int64     `db:"amount"`
		PaymentType *string   `db:"payment_type"`
		RecordedAt  time.Time `db:"created_at"`
	}
	if err := db.Select(&payments, `
		SELECT p.id, p.stay_id, p.payment_date, p.amount, p.payment_type::text AS payment_type, p.created_at
		FROM payments p
		WHERE p.stay_id = ANY($1) AND p.is_approved = true AND p.kind = 'rent'
	`, pq.Array(ids)); err != nil {
		return nil, err
	}
	for _, p := range payments {
		i := index[p.StayID]
		ledger[i].Credits = append(ledger[i].Credits, rentCredit{
			On: p.On, Amount: p.Amount, Kind: "rent", PaymentID: p.ID, PaymentType: p.PaymentType,
		})
	}

	// A settlement is dated the day they left (money.go). What the deposit
	// paid off is a credit like a payment; rent handed back comes off.
	var settled []struct {
		StayID    int64     `db:"stay_id"`
		On        time.Time `db:"end_date"`
		SettledAt time.Time `db:"created_at"`
		settlementFlow
	}
	if err := db.Select(&settled, `
		SELECT st.stay_id, s.end_date, st.created_at, '' AS month, 0 AS room_id,
		       st.deposit_paise, st.dues_paise, st.advance_returned_paise, st.refund_paise
		FROM settlements st
		JOIN stays s ON s.id = st.stay_id
		WHERE st.stay_id = ANY($1) AND s.end_date IS NOT NULL
	`, pq.Array(ids)); err != nil {
		return nil, err
	}
	notRent, shortfall := map[int64]int64{}, map[int64]int64{}
	settledAt := map[int64]time.Time{}
	for _, st := range settled {
		i := index[st.StayID]
		notRent[st.StayID] = shortfallBesidesRent(st.DepositPaise, st.DuesPaise, st.RefundPaise)
		shortfall[st.StayID] = max(0, -st.RefundPaise)
		settledAt[st.StayID] = st.SettledAt
		if r := settlementRent(st.DepositPaise, st.DuesPaise); r > 0 {
			ledger[i].Credits = append(ledger[i].Credits, rentCredit{On: st.On, Amount: r, Kind: "deposit_to_rent"})
		}
		ledger[i].AdvanceReturned += st.AdvanceReturned
	}

	var waived []struct {
		StayID       int64     `db:"stay_id"`
		On           time.Time `db:"created_at"`
		Month        string    `db:"month"`
		Amount       int64     `db:"amount"`
		SinceSettled bool      `db:"since_settled"`
	}
	if err := db.Select(&waived, `
		SELECT wv.stay_id, wv.created_at, TO_CHAR(wv.for_month, 'YYYY-MM') AS month, wv.amount,
		       EXISTS (SELECT 1 FROM settlements st
		               WHERE st.stay_id = wv.stay_id AND st.created_at < wv.created_at) AS since_settled
		FROM rent_waivers wv
		WHERE wv.stay_id = ANY($1)
		ORDER BY wv.stay_id, wv.created_at, wv.id
	`, pq.Array(ids)); err != nil {
		return nil, err
	}
	sinceSettled := map[int64][]rentWaiver{}
	for _, w := range waived {
		rw := rentWaiver{On: w.On, Amount: w.Amount, Month: w.Month}
		if w.SinceSettled {
			sinceSettled[w.StayID] = append(sinceSettled[w.StayID], rw)
			continue
		}
		s := &ledger[index[w.StayID]]
		s.Waived = append(s.Waived, rw)
	}
	paidSince := map[int64]int64{}
	for _, p := range payments {
		if at, ok := settledAt[p.StayID]; ok && p.RecordedAt.After(at) {
			paidSince[p.StayID] += p.Amount
		}
	}
	for stayID, ws := range sinceSettled {
		var letGo int64
		for _, w := range ws {
			letGo += w.Amount
		}
		paidAnyway := max(0, paidSince[stayID]+letGo-shortfall[stayID])
		s := &ledger[index[stayID]]
		s.Waived = append(s.Waived, waiversOnRent(ws, notRent[stayID], paidAnyway)...)
	}

	for _, s := range ledger {
		pieces, billed, _ := allocateRent(s, today)
		l.Pieces = append(l.Pieces, pieces...)
		l.Billed = append(l.Billed, billed...)
	}
	return l, nil
}
