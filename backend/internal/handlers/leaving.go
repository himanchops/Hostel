package handlers

import (
	"database/sql"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"
)

// indiaTime is where the hostel is. The server runs on UTC, so between
// midnight and 5:30 am its own "today" is the owner's yesterday, and a
// move-out dated today would look like the future.
var indiaTime = time.FixedZone("IST", 5*60*60+30*60)

const settledStayMessage = "This stay is settled. Undo the settlement on the tenant's page to change the day they left."

// leavingDateChanged says whether next is a different day from the one the
// stay already records.
func leavingDateChanged(current *time.Time, next time.Time) bool {
	return current == nil || !dateOnly(*current).Equal(dateOnly(next))
}

// inFuture says whether a leaving day hasn't come yet. The move-in day itself
// is always allowed: it is how someone due next week who isn't coming ends a
// stay that has a bed.
func inFuture(start, end, now time.Time) bool {
	return dateOnly(end).After(dateOnly(now.In(indiaTime))) && dateOnly(end).After(dateOnly(start))
}

// leavingDateProblem checks a new leaving day against what else is on record,
// and returns the sentence to show the owner, or "" when the day is fine.
// Every handler that writes stays.end_date asks it first.
//
// recorded is the day the stay already ended on, nil for an open stay. Only
// the nights a correction adds are checked for someone else in the bed: an
// overlap that is already on record isn't this change's doing, and refusing
// over it would block moving the date earlier, which is the way to fix it.
func leavingDateProblem(q sqlx.Queryer, stayID int64, start time.Time, recorded *time.Time, end, now time.Time) (string, error) {
	if inFuture(start, end, now) {
		return "That day hasn't come yet. Pick today or earlier.", nil
	}

	var lastMove *time.Time
	if err := sqlx.Get(q, &lastMove, `SELECT MAX(moved_on) FROM stay_moves WHERE stay_id = $1`, stayID); err != nil {
		return "", err
	}
	if lastMove != nil && dateOnly(end).Before(dateOnly(*lastMove)) {
		return "They changed beds on " + lastMove.Format("2 Jan 2006") + ". Pick that day or later.", nil
	}

	if recorded == nil || !dateOnly(end).After(dateOnly(*recorded)) {
		return "", nil
	}

	// Who slept where, and when: the bed each stay is in now, since its last
	// move, and the bed each move left. A leaving day is a free night, so
	// someone else may start on it.
	var next struct {
		FromDay    time.Time `db:"from_day"`
		SameTenant bool      `db:"same_tenant"`
	}
	err := sqlx.Get(q, &next, `
		WITH this AS (SELECT id, tenant_id, bed_id FROM stays WHERE id = $1),
		spans AS (
			SELECT s.id AS stay_id, s.tenant_id, s.bed_id,
			       COALESCE((SELECT MAX(m.moved_on) FROM stay_moves m WHERE m.stay_id = s.id), s.start_date) AS from_day,
			       s.end_date AS to_day
			FROM stays s
			UNION ALL
			SELECT s.id, s.tenant_id, m.from_bed_id,
			       COALESCE((SELECT p.moved_on FROM stay_moves p
			                 WHERE p.stay_id = m.stay_id AND (p.moved_on, p.id) < (m.moved_on, m.id)
			                 ORDER BY p.moved_on DESC, p.id DESC LIMIT 1), s.start_date),
			       m.moved_on
			FROM stay_moves m JOIN stays s ON s.id = m.stay_id
		)
		SELECT x.from_day, x.tenant_id = this.tenant_id AS same_tenant
		FROM spans x, this
		WHERE x.stay_id <> this.id
		  AND (x.bed_id = this.bed_id OR x.tenant_id = this.tenant_id)
		  AND x.from_day < $3
		  AND (x.to_day IS NULL OR x.to_day > $2)
		ORDER BY x.from_day LIMIT 1`,
		stayID, dateOnly(*recorded), dateOnly(end))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	from := next.FromDay.Format("2 Jan 2006")
	if next.SameTenant {
		return "Their next stay began on " + from + ". Pick that day or earlier.", nil
	}
	return "Someone else was in that bed from " + from + ". Pick that day or earlier.", nil
}
