package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	appMiddleware "github.com/winnow/hostel/internal/middleware"
)

// What the hostel costs (migration 019). Money out, by the day it was paid,
// the way All money counts money in. It is a third question beside the two in
// money.go: "what is left after paying for everything?" Nothing about rent,
// dues or deposits reads this table.

// expenseNames is what the form offers before the owner has typed any of
// their own, in the order it shows them. The owner chose these (Dec 2026);
// anything else is typed under Other.
var expenseNames = []string{"Electricity", "Water", "Internet", "Staff", "Cleaning"}

const (
	maxExpenseName = 40
	maxExpenseNote = 200
)

type Expense struct {
	ID     int64   `db:"id" json:"id"`
	Name   string  `db:"name" json:"name"`
	Amount int64   `db:"amount" json:"amount"`   // paise
	PaidOn string  `db:"paid_on" json:"paid_on"` // "2026-12-20"
	Notes  *string `db:"notes" json:"notes,omitempty"`
}

const expenseColumns = `id, name, amount, to_char(paid_on, 'YYYY-MM-DD') AS paid_on, notes`

type ExpenseHandler struct {
	db *sqlx.DB
}

func NewExpenseHandler(db *sqlx.DB) *ExpenseHandler {
	return &ExpenseHandler{db: db}
}

type expenseRequest struct {
	Name   string `json:"name"`
	Amount int64  `json:"amount"`  // paise
	PaidOn string `json:"paid_on"` // YYYY-MM-DD
	Notes  string `json:"notes"`
	// Monthly is "Comes every month": true starts or keeps the reminder, false
	// stops it, absent leaves it as it is.
	Monthly *bool `json:"monthly"`
	DueDay  int   `json:"due_day"` // 1 to 31, with Monthly true
}

// cleanName is the name as typed, tidied, in the app's own spelling when it is
// one of the app's names: "electricity " is Electricity.
func cleanName(raw string) string {
	name := strings.Join(strings.Fields(raw), " ")
	for _, known := range expenseNames {
		if strings.EqualFold(name, known) {
			return known
		}
	}
	return name
}

// check returns the day it was paid, or the sentence to show the owner.
// name must already be clean.
func (r expenseRequest) check(name string, now time.Time) (time.Time, string) {
	if name == "" || strings.EqualFold(name, "other") {
		return time.Time{}, "Say what it was for, like Painting."
	}
	if len([]rune(name)) > maxExpenseName {
		return time.Time{}, fmt.Sprintf("Keep what it was for to %d characters. The rest can go in the note.", maxExpenseName)
	}
	if r.Amount <= 0 {
		return time.Time{}, "Type the amount in rupees, like 2500."
	}
	if len([]rune(strings.TrimSpace(r.Notes))) > maxExpenseNote {
		return time.Time{}, fmt.Sprintf("Keep the note to %d characters.", maxExpenseNote)
	}
	paidOn, err := time.Parse("2006-01-02", r.PaidOn)
	if err != nil {
		return time.Time{}, "Pick the day it was paid."
	}
	if paidOn.After(dateOnly(now.In(indiaTime))) {
		return time.Time{}, "That day hasn't come yet. Pick today or earlier."
	}
	if r.Monthly != nil && *r.Monthly {
		if r.DueDay < 1 || r.DueDay > 31 {
			return time.Time{}, "The due day is a number from 1 to 31."
		}
	}
	return paidOn, ""
}

// ownSpelling is how the owner already writes this name, if they do, so
// "painting" joins "Painting". except is the expense being edited: fixing
// the spelling of the only one must stick.
func ownSpelling(q sqlx.Queryer, ownerID, except int64, name string) (string, error) {
	var known string
	err := sqlx.Get(q, &known, `
		SELECT name FROM expenses
		WHERE owner_id = $1 AND id <> $2 AND lower(name) = lower($3)
		ORDER BY paid_on DESC, id DESC LIMIT 1`, ownerID, except, name)
	if errors.Is(err, sql.ErrNoRows) {
		return name, nil
	}
	return known, err
}

// setMonthly starts, moves or stops the reminder for a name, as asked.
func setMonthly(tx *sqlx.Tx, ownerID int64, name string, req expenseRequest, paidOn time.Time) error {
	if req.Monthly == nil {
		return nil
	}
	if !*req.Monthly {
		_, err := tx.Exec(`DELETE FROM monthly_bills WHERE owner_id = $1 AND name = $2`, ownerID, name)
		return err
	}
	_, err := tx.Exec(`
		INSERT INTO monthly_bills (owner_id, name, due_day, first_month) VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner_id, name) DO UPDATE SET due_day = EXCLUDED.due_day`,
		ownerID, name, req.DueDay, firstBillMonth(paidOn, req.DueDay))
	return err
}

// followName keeps a reminder with its expenses after the last one under a
// name is renamed or deleted: renamed, it takes the new name; deleted, or
// merged into a name that has its own reminder, it goes.
func followName(tx *sqlx.Tx, ownerID int64, was, now string) error {
	var left int
	if err := tx.Get(&left, `SELECT COUNT(*) FROM expenses WHERE owner_id = $1 AND name = $2`, ownerID, was); err != nil {
		return err
	}
	if left > 0 {
		return nil
	}
	if now != "" {
		if _, err := tx.Exec(`
			UPDATE monthly_bills SET name = $3
			WHERE owner_id = $1 AND name = $2
			  AND NOT EXISTS (SELECT 1 FROM monthly_bills o WHERE o.owner_id = $1 AND o.name = $3)`,
			ownerID, was, now); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM monthly_bills WHERE owner_id = $1 AND name = $2`, ownerID, was)
	return err
}

// showName brings back the button of a name typed again under Other. A name with
// a monthly reminder is left alone: it was filled in by the reminder, not
// typed.
func showName(tx *sqlx.Tx, ownerID int64, name string) error {
	_, err := tx.Exec(`
		DELETE FROM hidden_expense_names h
		WHERE h.owner_id = $1 AND lower(h.name) = lower($2)
		  AND NOT EXISTS (SELECT 1 FROM monthly_bills b WHERE b.owner_id = $1 AND b.name = $2)`,
		ownerID, name)
	return err
}

func noteArg(raw string) *string {
	if note := strings.TrimSpace(raw); note != "" {
		return &note
	}
	return nil
}

// Create records something the owner paid for.
// POST /api/expenses
func (h *ExpenseHandler) Create(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	var req expenseRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid request body"))
	}
	name := cleanName(req.Name)
	paidOn, problem := req.check(name, time.Now())
	if problem != "" {
		return c.JSON(http.StatusBadRequest, errorResponse(problem))
	}

	tx, err := h.db.Beginx()
	if err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	defer tx.Rollback()
	if name, err = ownSpelling(tx, ownerID, 0, name); err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	var out Expense
	if err := tx.QueryRowx(`
		INSERT INTO expenses (owner_id, name, amount, paid_on, notes)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+expenseColumns,
		ownerID, name, req.Amount, paidOn, noteArg(req.Notes),
	).StructScan(&out); err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	if err := showName(tx, ownerID, name); err != nil {
		return serverError(c, err, "failed to save the expense's button")
	}
	if err := setMonthly(tx, ownerID, name, req, paidOn); err != nil {
		return serverError(c, err, "failed to save the monthly reminder")
	}
	if err := tx.Commit(); err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	return c.JSON(http.StatusCreated, out)
}

// Update corrects one.
// PUT /api/expenses/:id
func (h *ExpenseHandler) Update(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid expense id"))
	}
	var req expenseRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid request body"))
	}
	name := cleanName(req.Name)
	paidOn, problem := req.check(name, time.Now())
	if problem != "" {
		return c.JSON(http.StatusBadRequest, errorResponse(problem))
	}

	tx, err := h.db.Beginx()
	if err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	defer tx.Rollback()
	var was string
	err = tx.Get(&was, `SELECT name FROM expenses WHERE id = $1 AND owner_id = $2 FOR UPDATE`, id, ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return c.JSON(http.StatusNotFound, errorResponse("expense not found"))
	}
	if err != nil {
		return serverError(c, err, "failed to load the expense")
	}
	if name, err = ownSpelling(tx, ownerID, id, name); err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	var out Expense
	if err := tx.QueryRowx(`
		UPDATE expenses SET name = $3, amount = $4, paid_on = $5, notes = $6
		WHERE id = $1 AND owner_id = $2
		RETURNING `+expenseColumns,
		id, ownerID, name, req.Amount, paidOn, noteArg(req.Notes),
	).StructScan(&out); err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	if was != name {
		if err := followName(tx, ownerID, was, name); err != nil {
			return serverError(c, err, "failed to move the monthly reminder")
		}
		if err := showName(tx, ownerID, name); err != nil {
			return serverError(c, err, "failed to save the expense's button")
		}
	}
	if err := setMonthly(tx, ownerID, name, req, paidOn); err != nil {
		return serverError(c, err, "failed to save the monthly reminder")
	}
	if err := tx.Commit(); err != nil {
		return serverError(c, err, "failed to save the expense")
	}
	return c.JSON(http.StatusOK, out)
}

// Delete removes one entered by mistake.
// DELETE /api/expenses/:id
func (h *ExpenseHandler) Delete(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid expense id"))
	}
	tx, err := h.db.Beginx()
	if err != nil {
		return serverError(c, err, "failed to delete the expense")
	}
	defer tx.Rollback()
	var was string
	err = tx.Get(&was, `DELETE FROM expenses WHERE id = $1 AND owner_id = $2 RETURNING name`, id, ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return c.JSON(http.StatusNotFound, errorResponse("expense not found"))
	}
	if err != nil {
		return serverError(c, err, "failed to delete the expense")
	}
	if err := followName(tx, ownerID, was, ""); err != nil {
		return serverError(c, err, "failed to stop the monthly reminder")
	}
	if err := tx.Commit(); err != nil {
		return serverError(c, err, "failed to delete the expense")
	}
	return c.NoContent(http.StatusNoContent)
}

// HideName takes one of the owner's own names off the form's buttons. Nothing
// entered under it changes, and neither does its reminder.
// POST /api/expenses/hide-name
func (h *ExpenseHandler) HideName(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	var req struct {
		Name string `json:"name"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid request body"))
	}
	name := cleanName(req.Name)
	if slices.Contains(expenseNames, name) {
		return c.JSON(http.StatusBadRequest, errorResponse("Only a button you added yourself can be removed."))
	}
	res, err := h.db.Exec(`
		INSERT INTO hidden_expense_names (owner_id, name)
		SELECT DISTINCT owner_id, name FROM expenses WHERE owner_id = $1 AND name = $2
		ON CONFLICT (owner_id, name) DO UPDATE SET name = EXCLUDED.name`, ownerID, name)
	if err != nil {
		return serverError(c, err, "failed to remove the button")
	}
	if n, err := res.RowsAffected(); err != nil {
		return serverError(c, err, "failed to remove the button")
	} else if n == 0 {
		return c.JSON(http.StatusNotFound, errorResponse("That button is already gone."))
	}
	return c.NoContent(http.StatusNoContent)
}

// expenseForm is what the Add expense form offers, and the bills waiting.
type expenseForm struct {
	Names []string      `json:"names"` // the app's own
	Own   []string      `json:"own"`   // the owner's, latest used first, less those hidden
	Bills []monthlyBill `json:"bills"` // every reminder running
	Due   []DueBill     `json:"due"`   // the ones to enter now
}

// GET /api/expenses/form
func (h *ExpenseHandler) Form(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	own := []string{}
	if err := h.db.Select(&own, `
		SELECT name FROM expenses e WHERE owner_id = $1
		  AND NOT EXISTS (SELECT 1 FROM hidden_expense_names h
		                  WHERE h.owner_id = $1 AND lower(h.name) = lower(e.name))
		GROUP BY name ORDER BY MAX(created_at) DESC, name`, ownerID); err != nil {
		return serverError(c, err, "failed to load what expenses are for")
	}
	own = slices.DeleteFunc(own, func(n string) bool { return slices.Contains(expenseNames, n) })
	bills, err := loadMonthlyBills(h.db, ownerID)
	if err != nil {
		return serverError(c, err, "failed to load monthly bills")
	}
	due, err := loadDueBills(h.db, ownerID, bills, time.Now().In(indiaTime))
	if err != nil {
		return serverError(c, err, "failed to work out which bills are due")
	}
	return c.JSON(http.StatusOK, expenseForm{Names: expenseNames, Own: own, Bills: bills, Due: due})
}

// ── For Insights ─────────────────────────────────────────────────────────────

// SpendLine is everything spent on one thing over the range.
type SpendLine struct {
	Name        string `json:"name"`
	AmountPaise int64  `json:"amount_paise"`
	Count       int    `json:"count"`
}

// monthSpend is one month's costs. Count says whether anything was entered at
// all: a month with nothing entered is unknown, not free.
type monthSpend struct {
	Spent int64
	Count int
}

func loadExpenses(db *sqlx.DB, ownerID int64, from, to time.Time) ([]Expense, error) {
	out := []Expense{}
	err := db.Select(&out, `
		SELECT `+expenseColumns+` FROM expenses
		WHERE owner_id = $1 AND expenses.paid_on >= $2 AND expenses.paid_on < $3
		ORDER BY expenses.paid_on DESC, id DESC`,
		ownerID, from.Format("2006-01-02"), to.Format("2006-01-02"))
	return out, err
}

func spendByMonth(expenses []Expense) map[string]monthSpend {
	out := map[string]monthSpend{}
	for _, e := range expenses {
		m := out[e.PaidOn[:7]]
		m.Spent += e.Amount
		m.Count++
		out[e.PaidOn[:7]] = m
	}
	return out
}

// spendByName adds up the range by what it was for, biggest first.
func spendByName(expenses []Expense) []SpendLine {
	at := map[string]int{}
	out := []SpendLine{}
	for _, e := range expenses {
		i, seen := at[e.Name]
		if !seen {
			i = len(out)
			at[e.Name] = i
			out = append(out, SpendLine{Name: e.Name})
		}
		out[i].AmountPaise += e.Amount
		out[i].Count++
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AmountPaise != out[j].AmountPaise {
			return out[i].AmountPaise > out[j].AmountPaise
		}
		return out[i].Name < out[j].Name
	})
	return out
}
