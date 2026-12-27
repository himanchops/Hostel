package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	appMiddleware "github.com/winnow/hostel/internal/middleware"
	"github.com/winnow/hostel/internal/models"
)

type SettlementHandler struct {
	db *sqlx.DB
}

func NewSettlementHandler(db *sqlx.DB) *SettlementHandler {
	return &SettlementHandler{db: db}
}

// An owner adding more than this many lines to one settlement is a sign
// something has gone wrong (a runaway loop in the UI, a pasted payload), not a
// genuinely complicated move-out.
const maxAdjustments = 30
const maxAdjustmentLabel = 120

// settlementStayRow is everything the settlement math needs about a stay.
//
// Two deposit figures, and only one of them is money. DepositAgreed is the
// rent term typed at intake; DepositHeld is what arrived as deposit payments.
// The calculator refunds DepositHeld. It used to refund the agreed figure,
// which offered a tenant who had paid nothing their "deposit" back — the UX
// audit's first blocker.
type settlementStayRow struct {
	StayID        int64      `db:"stay_id"`
	TenantID      int64      `db:"tenant_id"`
	TenantName    string     `db:"tenant_name"`
	RentAmount    int64      `db:"rent_amount"`
	DepositAgreed int64      `db:"deposit_agreed"`
	DepositHeld   int64      `db:"deposit_held"`
	RentCycle     string     `db:"rent_cycle"`
	StartDate     time.Time  `db:"start_date"`
	EndDate       *time.Time `db:"end_date"`
	NoticeDate    *time.Time `db:"notice_date"`
	ExpectedEnd   *time.Time `db:"expected_end_date"`
	Booking       bool       `db:"booking"`    // never had a bed: see endedCycles
	TotalPaid     int64      `db:"total_paid"` // rent payments only
	Waived        int64      `db:"waived"`     // rent waived before settling (waivers.go)
	// Schedule is the stay's rent over time (migration 011); flat unless the
	// rent was ever changed from a date.
	Schedule rentSchedule `db:"-"`
}

// dues is what the stay owes if it ends on end; negative is rent paid ahead.
// A booking that never got a bed owes nothing, so all it paid is ahead.
func (s settlementStayRow) dues(end time.Time) (int64, int) {
	if s.Booking {
		return -s.TotalPaid, 0
	}
	dues, cycles := duesForSchedule(s.schedule(), s.RentCycle, s.StartDate, end, s.TotalPaid)
	// Rent waived comes off what they owe, down to zero and never into rent
	// paid ahead (waiverCredit).
	return dues - waiverCredit(dues+s.TotalPaid, s.TotalPaid, s.Waived), cycles
}

// schedule returns the stay's rent schedule, flat when none was loaded.
func (s settlementStayRow) schedule() rentSchedule {
	if len(s.Schedule) > 0 {
		return s.Schedule
	}
	return flatSchedule(s.StartDate, s.RentAmount)
}

// SettlementPreview is the calculator's opening position: what the owner owes
// the tenant before anyone types an adjustment.
//
// The workings (cycles billed, expected, paid) travel with the answer on
// purpose. The one number the owner will argue with is dues — this is the
// screen where they find out the tenant is being billed for a cycle they
// thought had been waived, and "₹7,500 outstanding" alone gives them nothing
// to check it against.
type SettlementPreview struct {
	StayID     int64  `json:"stay_id"`
	TenantName string `json:"tenant_name"`
	// DepositPaise is the deposit actually received — approved deposit
	// payments — and is the figure the refund is built on. DepositAgreedPaise
	// is the intake term, returned so the drawer can say "₹16,000 agreed ·
	// ₹0 received" instead of letting the owner assume the two are the same.
	DepositPaise       int64  `json:"deposit_paise"`
	DepositAgreedPaise int64  `json:"deposit_agreed_paise"`
	DuesPaise          int64  `json:"dues_paise"`    // signed: negative = tenant paid ahead
	AdvancePaise       int64  `json:"advance_paise"` // rent paid beyond what was billed; 0 if they owe
	RefundPaise        int64  `json:"refund_paise"`  // the opening position, before adjustments
	EndDate            string `json:"end_date"`      // the date dues are billed up to
	AlreadyEnded       bool   `json:"already_ended"` // the stay had ended before this settlement
	RentAmount         int64  `json:"rent_amount"`
	RentCycle          string `json:"rent_cycle"`
	StartDate          string `json:"start_date"`
	CyclesBilled       int    `json:"cycles_billed"`
	TotalExpected      int64  `json:"total_expected"`
	TotalPaid          int64  `json:"total_paid"`

	// The notice, for the move-out sheet's default. The house rule: rent is
	// never refunded, and the deposit comes back only to someone who gave
	// notice. Notice is expected by the start of their last rent month — the
	// day they pay for the month they leave in — which is NoticeBy. The sheet
	// proposes; the owner decides, and can return a deposit with no notice.
	NoticeDate      *string `json:"notice_date,omitempty"`
	ExpectedEndDate *string `json:"expected_end_date,omitempty"`
	NoticeBy        string  `json:"notice_by"`
	NoticeOnTime    bool    `json:"notice_on_time"`
}

type createSettlementRequest struct {
	Adjustments []models.Adjustment `json:"adjustments"`
	Notes       string              `json:"notes"`
	RefundPaise int64               `json:"refund_paise"`
	EndDate     string              `json:"end_date"` // YYYY-MM-DD; on a stay that already ended, corrects the day it ended
	// How much of a rent advance to hand back. Absent means all of it, which
	// keeps the generous reading as the default: it is the tenant's money
	// until the owner decides otherwise. Send 0 explicitly to keep it.
	AdvanceReturnedPaise *int64 `json:"advance_returned_paise"`
	// How the refund went back: "cash" or "online". Only meaningful when
	// something was handed back; ignored otherwise.
	RefundMethod *string `json:"refund_method"`
	// How much of what they still owe the owner is letting go, because it is
	// not coming. Recorded as a waiver made with the settlement, so they are
	// off Payments from the start. Only when they owe, and never more.
	LetGoPaise int64 `json:"let_go_paise"`
}

// validateLetGo keeps what is let go inside what they owe.
func validateLetGo(letGo, refund int64) error {
	if letGo < 0 {
		return errors.New("let_go_paise cannot be negative")
	}
	if owed := max(0, -refund); letGo > owed {
		return fmt.Errorf("They owe %s, so that's the most you can let go.", rupees(owed))
	}
	return nil
}

// noticeBy is the latest day notice counts as on time for a stay ending on
// end: the start of the rent cycle they leave in. A tenant leaving on 10 Nov
// whose rent falls on the 15th pays for 15 Oct–14 Nov on 15 Oct, and that is
// when they are expected to say it is their last month.
func noticeBy(start time.Time, cycle string, end time.Time) time.Time {
	return cycleStart(dateOnly(start), cyclesThroughEnd(start, end, cycle), cycle)
}

// noticeOnTime says whether a notice given on notice counts for a stay that
// ends on end. No notice is never on time.
func noticeOnTime(start time.Time, cycle string, notice *time.Time, end time.Time) bool {
	return notice != nil && !dateOnly(*notice).After(noticeBy(start, cycle, end))
}

// duesFor returns rent outstanding at `until`, and the cycle count behind it.
//
// Signed deliberately: a tenant who paid three months up front and leaves after
// two is owed that month back, and clamping the number at zero would quietly
// pocket it. The refund line adds it back.
func duesFor(rent int64, cycle string, start, until time.Time, totalPaid int64) (dues int64, cycles int) {
	return duesForSchedule(flatSchedule(start, rent), cycle, start, until, totalPaid)
}

// duesForSchedule is duesFor for a rent that may have changed partway: each
// cycle is billed at the rent in effect when it began.
func duesForSchedule(sched rentSchedule, cycle string, start, until time.Time, totalPaid int64) (dues int64, cycles int) {
	cycles = cyclesThroughEnd(start, until, cycle)
	return sched.billed(start, cycle, 0, cycles) - totalPaid, cycles
}

// advanceHeld is how much rent the tenant has paid beyond what was billed.
// Zero when they owe money rather than the other way round.
func advanceHeld(dues int64) int64 {
	if dues < 0 {
		return -dues
	}
	return 0
}

// refundFor is the whole calculator: deposit back, outstanding rent withheld,
// whatever share of a rent advance the owner decided to return, adjustments
// applied. Negative means the tenant owes the owner.
//
// `deposit` is the deposit HELD — money received as deposit payments — never
// the figure agreed at intake. Passing the agreed term here is how a tenant
// who paid nothing was once offered a refund.
//
// The advance is a separate term rather than falling out of a signed `dues`.
// Subtracting a negative would hand the whole advance back automatically, which
// silently makes a policy decision — return all of it, some, or none is the
// owner's call at the counter, and this app should not be quietly taking it.
// Callers pass 0 for advanceReturned whenever dues is positive; validated in
// validateAdvanceReturned rather than assumed here.
func refundFor(deposit, dues, advanceReturned int64, adjustments []models.Adjustment) int64 {
	refund := deposit + advanceReturned
	if dues > 0 {
		refund -= dues
	}
	for _, a := range adjustments {
		refund += a.AmountPaise
	}
	return refund
}

// validateAdvanceReturned keeps the decision inside what actually exists: an
// owner cannot return more advance than was paid, cannot return a negative
// amount, and cannot return an advance at all when the tenant owes rent.
func validateAdvanceReturned(dues, advanceReturned int64) error {
	held := advanceHeld(dues)
	if advanceReturned < 0 {
		return errors.New("advance_returned_paise cannot be negative")
	}
	if advanceReturned > held {
		if held == 0 {
			return errors.New("this tenant has no rent paid in advance to return")
		}
		return fmt.Errorf("cannot return more advance than was paid: %d paise held", held)
	}
	return nil
}

// refundMethod checks how a refund went back. Nothing handed back means
// nothing to record, whatever was sent; something handed back may say cash or
// online, or nothing for a client that does not ask.
func refundMethod(sent *string, refund int64) (*string, error) {
	if sent == nil || *sent == "" || refund <= 0 {
		return nil, nil
	}
	if *sent != "cash" && *sent != "online" {
		return nil, errors.New(`refund_method must be "cash" or "online"`)
	}
	return sent, nil
}

// validateAdjustments rejects rows that would make the stored settlement
// unreadable later. A zero amount is allowed — "Cleaning charge — waived" is a
// line an owner may well want on the record.
func validateAdjustments(adjustments []models.Adjustment) error {
	if len(adjustments) > maxAdjustments {
		return fmt.Errorf("a settlement cannot have more than %d adjustments", maxAdjustments)
	}
	for _, a := range adjustments {
		if strings.TrimSpace(a.Label) == "" {
			return errors.New("every adjustment needs a label saying what it is for")
		}
		if len([]rune(a.Label)) > maxAdjustmentLabel {
			return fmt.Errorf("adjustment labels must be %d characters or fewer", maxAdjustmentLabel)
		}
	}
	return nil
}

// loadSettlementStay fetches one stay scoped to the owner. Payment totals come
// from correlated subqueries, not a JOIN — joining to payments returns one row
// per payment and multiplies the per-stay figures (see docs/PROGRESS.md).
//
// Rent and deposit are summed separately. A deposit payment that counted as
// rent would show up again as an "advance" and be refunded twice.
func (h *SettlementHandler) loadSettlementStay(stayID, ownerID int64) (settlementStayRow, error) {
	var row settlementStayRow
	err := h.db.Get(&row, `
		SELECT
			s.id             AS stay_id,
			s.tenant_id,
			t.name           AS tenant_name,
			s.rent_amount,
			s.deposit_amount AS deposit_agreed,
			s.rent_cycle,
			s.start_date,
			s.end_date,
			s.notice_date,
			s.expected_end_date,
			s.bed_id IS NULL AS booking,
			COALESCE((
				SELECT SUM(p.amount) FROM payments p
				WHERE p.stay_id = s.id AND p.is_approved = true AND p.kind = 'rent'
			), 0) AS total_paid,
			`+waivedBeforeSQL+` AS waived,
			COALESCE((
				SELECT SUM(p.amount) FROM payments p
				WHERE p.stay_id = s.id AND p.is_approved = true AND p.kind = 'deposit'
			), 0) AS deposit_held
		FROM stays s
		JOIN tenants t ON t.id = s.tenant_id
		WHERE s.id = $1 AND t.owner_id = $2`,
		stayID, ownerID,
	)
	if err != nil {
		return row, err
	}
	schedules, err := rentSchedules(h.db, []int64{row.StayID})
	if err != nil {
		return row, err
	}
	row.Schedule = scheduleFor(schedules, row.StayID, row.StartDate, row.RentAmount)
	return row, nil
}

// settlementDate decides which date rent is billed up to.
//
// A stay that already ended is billed to the day it records, unless the
// request names another: settling is where the owner corrects a wrong leaving
// day, and Create writes the corrected day to the stay in the same
// transaction, so the settlement and the ledger always describe one move-out.
func settlementDate(stay settlementStayRow, requested string, today time.Time) (time.Time, error) {
	if requested == "" && stay.EndDate != nil {
		return dateOnly(*stay.EndDate), nil
	}
	if requested == "" {
		return today, nil
	}
	asked, err := time.Parse("2006-01-02", requested)
	if err != nil {
		return time.Time{}, errors.New("invalid end_date format, use YYYY-MM-DD")
	}
	asked = dateOnly(asked)
	// A booking can be cancelled before the day they were due to arrive.
	// Create then moves its start back to that day, so the stay still never
	// ends before it begins.
	if asked.Before(dateOnly(stay.StartDate)) && !stay.Booking {
		return time.Time{}, errors.New("end_date cannot be before the stay's start date")
	}
	return asked, nil
}

func (h *SettlementHandler) previewFor(stay settlementStayRow, endDate time.Time) SettlementPreview {
	dues, cycles := stay.dues(endDate)
	advance := advanceHeld(dues)
	day := func(t *time.Time) *string {
		if t == nil {
			return nil
		}
		s := dateOnly(*t).Format("2006-01-02")
		return &s
	}
	return SettlementPreview{
		NoticeDate:         day(stay.NoticeDate),
		ExpectedEndDate:    day(stay.ExpectedEnd),
		NoticeBy:           noticeBy(stay.StartDate, stay.RentCycle, endDate).Format("2006-01-02"),
		NoticeOnTime:       noticeOnTime(stay.StartDate, stay.RentCycle, stay.NoticeDate, endDate),
		StayID:             stay.StayID,
		TenantName:         stay.TenantName,
		DepositPaise:       stay.DepositHeld,
		DepositAgreedPaise: stay.DepositAgreed,
		DuesPaise:          dues,
		AdvancePaise:       advance,
		// The opening position returns the advance in full — the same figure
		// this endpoint gave before the choice existed, and the safer default
		// to show an owner who never touches the control.
		RefundPaise:   refundFor(stay.DepositHeld, dues, advance, nil),
		EndDate:       endDate.Format("2006-01-02"),
		AlreadyEnded:  stay.EndDate != nil,
		RentAmount:    stay.RentAmount,
		RentCycle:     stay.RentCycle,
		StartDate:     dateOnly(stay.StartDate).Format("2006-01-02"),
		CyclesBilled:  cycles,
		TotalExpected: stay.schedule().billed(stay.StartDate, stay.RentCycle, 0, cycles),
		TotalPaid:     stay.TotalPaid,
	}
}

// Preview computes the settlement for a stay without recording anything.
// GET /api/stays/:id/settlement-preview?end_date=YYYY-MM-DD
func (h *SettlementHandler) Preview(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	stayID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid stay id"))
	}

	stay, err := h.loadSettlementStay(stayID, ownerID)
	if err != nil {
		return c.JSON(http.StatusNotFound, errorResponse("stay not found"))
	}

	endDate, err := settlementDate(stay, c.QueryParam("end_date"), dateOnly(time.Now()))
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse(err.Error()))
	}
	// The same check as Create, so a day that can't be saved says so when it
	// is picked rather than after the money is agreed.
	if leavingDateChanged(stay.EndDate, endDate) {
		problem, err := leavingDateProblem(h.db, stayID, stay.StartDate, stay.EndDate, endDate, time.Now())
		if err != nil {
			return serverError(c, err, "failed to work out the settlement")
		}
		if problem != "" {
			return c.JSON(http.StatusBadRequest, errorResponse(problem))
		}
	}

	return c.JSON(http.StatusOK, h.previewFor(stay, endDate))
}

// Create records a settlement and ends the stay in one transaction.
// POST /api/stays/:id/settlement
func (h *SettlementHandler) Create(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	stayID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid stay id"))
	}

	var req createSettlementRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid request body"))
	}
	if err := validateAdjustments(req.Adjustments); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse(err.Error()))
	}

	stay, err := h.loadSettlementStay(stayID, ownerID)
	if err != nil {
		return c.JSON(http.StatusNotFound, errorResponse("stay not found"))
	}

	var existing int
	if err := h.db.Get(&existing, `SELECT COUNT(*) FROM settlements WHERE stay_id = $1`, stayID); err != nil {
		return serverError(c, err, "failed to check for an existing settlement")
	}
	if existing > 0 {
		return c.JSON(http.StatusConflict, errorResponse("this stay has already been settled"))
	}

	endDate, err := settlementDate(stay, req.EndDate, dateOnly(time.Now()))
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse(err.Error()))
	}

	moved := leavingDateChanged(stay.EndDate, endDate)
	if moved {
		problem, err := leavingDateProblem(h.db, stayID, stay.StartDate, stay.EndDate, endDate, time.Now())
		if err != nil {
			return serverError(c, err, "failed to settle stay")
		}
		if problem != "" {
			return c.JSON(http.StatusBadRequest, errorResponse(problem))
		}
	}

	dues, _ := stay.dues(endDate)

	// Omitting the field returns the whole advance, so a client written before
	// the choice existed keeps behaving the way it always did.
	advanceReturned := advanceHeld(dues)
	if req.AdvanceReturnedPaise != nil {
		advanceReturned = *req.AdvanceReturnedPaise
	}
	if err := validateAdvanceReturned(dues, advanceReturned); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse(err.Error()))
	}

	// The client's arithmetic is checked, never trusted. The realistic failure
	// is not a malicious payload but a stale drawer: a payment recorded in
	// another tab between opening the calculator and confirming it moves dues,
	// and the owner would otherwise hand over a refund computed from numbers
	// that are no longer true.
	refund := refundFor(stay.DepositHeld, dues, advanceReturned, req.Adjustments)
	if refund != req.RefundPaise {
		return c.JSON(http.StatusBadRequest, errorResponse(fmt.Sprintf(
			"refund does not match: you sent %d paise, the figures give %d. Reopen the settlement to pick up the latest payments.",
			req.RefundPaise, refund)))
	}

	if err := validateLetGo(req.LetGoPaise, refund); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse(err.Error()))
	}

	adjustments := models.Adjustments(req.Adjustments)
	if adjustments == nil {
		adjustments = models.Adjustments{}
	}
	var notes *string
	if trimmed := strings.TrimSpace(req.Notes); trimmed != "" {
		notes = &trimmed
	}
	method, err := refundMethod(req.RefundMethod, refund)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse(err.Error()))
	}

	// One transaction: a settlement that records a refund without ending the
	// stay would leave the bed occupied by someone who has been paid out.
	tx, err := h.db.Beginx()
	if err != nil {
		return serverError(c, err, "failed to settle stay")
	}
	defer tx.Rollback()

	var settlement models.Settlement
	err = tx.QueryRowx(
		`INSERT INTO settlements (stay_id, deposit_paise, dues_paise, advance_returned_paise, adjustments, refund_paise, refund_method, notes)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING id, stay_id, deposit_paise, dues_paise, advance_returned_paise, adjustments, refund_paise, refund_method::text, notes, created_at`,
		stayID, stay.DepositHeld, dues, advanceReturned, adjustments, refund, method, notes,
	).StructScan(&settlement)
	if err != nil {
		return serverError(c, err, "failed to record the settlement")
	}

	// A booking cancelled before its arrival day is dated the day it was
	// cancelled, start and end alike, and its opening rent step moves with
	// it, as editing a start date does.
	if start := dateOnly(stay.StartDate); endDate.Before(start) {
		if _, err := tx.Exec(
			`UPDATE stay_rent_changes SET effective_date = $1 WHERE stay_id = $2 AND effective_date = $3`,
			endDate, stayID, start,
		); err != nil {
			return serverError(c, err, "failed to cancel the booking")
		}
		if _, err := tx.Exec(`UPDATE stays SET start_date = $1 WHERE id = $2`, endDate, stayID); err != nil {
			return serverError(c, err, "failed to cancel the booking")
		}
	}

	if moved {
		if _, err := tx.Exec(
			`UPDATE stays SET end_date = $1, updated_at = NOW() WHERE id = $2`,
			endDate, stayID,
		); err != nil {
			return serverError(c, err, "failed to end the stay")
		}
	}

	// clock_timestamp(), not NOW(): inside one transaction NOW() is the
	// settlement's own created_at, and only a waiver made after a settlement
	// comes off its shortfall (waivedAfterSQL).
	if req.LetGoPaise > 0 {
		if _, err := tx.Exec(
			`INSERT INTO rent_waivers (stay_id, amount, for_month, created_at) VALUES ($1, $2, $3, clock_timestamp())`,
			stayID, req.LetGoPaise, monthStart(endDate),
		); err != nil {
			return serverError(c, err, "failed to record what was let go")
		}
	}

	if err := tx.Commit(); err != nil {
		return serverError(c, err, "failed to settle stay")
	}
	return c.JSON(http.StatusCreated, settlement)
}

// Undo removes a stay's settlement so its payments can be corrected and the
// stay settled again. The stay stays ended on the same day: undoing the
// paperwork doesn't move anyone back in. If that day was wrong, settling
// again corrects it (settlementDate). Any refund already handed over is
// the owner's to account for when they settle again.
//
// What was let go since the settlement goes with it. It was let off that
// settlement's shortfall; kept, it would come off the rent owed when they
// settle again and could hand back deposit that was never due.
// DELETE /api/stays/:id/settlement
func (h *SettlementHandler) Undo(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	stayID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid stay id"))
	}
	tx, err := h.db.Beginx()
	if err != nil {
		return serverError(c, err, "failed to undo the settlement")
	}
	defer tx.Rollback()
	if _, err := tx.Exec(
		`DELETE FROM rent_waivers wv
		 USING settlements st, stays s, tenants t
		 WHERE wv.stay_id = $1 AND st.stay_id = wv.stay_id AND wv.created_at > st.created_at
		   AND s.id = wv.stay_id AND t.id = s.tenant_id AND t.owner_id = $2`,
		stayID, ownerID,
	); err != nil {
		return serverError(c, err, "failed to undo the settlement")
	}
	result, err := tx.Exec(
		`DELETE FROM settlements st
		 USING stays s, tenants t
		 WHERE st.stay_id = $1 AND s.id = st.stay_id AND t.id = s.tenant_id AND t.owner_id = $2`,
		stayID, ownerID,
	)
	if err != nil {
		return serverError(c, err, "failed to undo the settlement")
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return c.JSON(http.StatusNotFound, errorResponse("this stay has no settlement"))
	}
	if err := tx.Commit(); err != nil {
		return serverError(c, err, "failed to undo the settlement")
	}
	return c.NoContent(http.StatusNoContent)
}

// ListByTenant returns every settlement across a tenant's stays, keyed by stay
// on the client.
//
// One request rather than one per stay: the tenant page needs to badge each
// ended stay as settled, and a tenant with a five-stay history would otherwise
// fire five requests to render a badge.
// GET /api/tenants/:id/settlements
func (h *SettlementHandler) ListByTenant(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	tenantID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid tenant id"))
	}

	var count int
	if err := h.db.Get(&count, `SELECT COUNT(*) FROM tenants WHERE id = $1 AND owner_id = $2`, tenantID, ownerID); err != nil {
		return serverError(c, err, "failed to fetch settlements")
	}
	if count == 0 {
		return c.JSON(http.StatusNotFound, errorResponse("tenant not found"))
	}

	var settlements []models.Settlement
	err = h.db.Select(&settlements, `
		SELECT st.id, st.stay_id, st.deposit_paise, st.dues_paise, st.advance_returned_paise,
		       st.adjustments, st.refund_paise, st.refund_method::text AS refund_method, st.notes, st.created_at
		FROM settlements st
		JOIN stays s ON s.id = st.stay_id
		WHERE s.tenant_id = $1
		ORDER BY st.created_at DESC`,
		tenantID,
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return serverError(c, err, "failed to fetch settlements")
	}
	if settlements == nil {
		settlements = []models.Settlement{}
	}
	return c.JSON(http.StatusOK, settlements)
}
