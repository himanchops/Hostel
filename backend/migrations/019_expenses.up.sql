-- What the hostel costs to run (owner, Dec 2026): electricity, wages, paint,
-- so Insights can say what is left after all of it.
--
-- name is what it was for: one of the app's own (Electricity, Staff, …) or the
-- owner's words ("Painting"). The server keeps one spelling per owner, so equal
-- names are equal strings.
CREATE TABLE expenses (
    id BIGSERIAL PRIMARY KEY,
    owner_id BIGINT NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (name <> ''),
    amount BIGINT NOT NULL CHECK (amount > 0), -- In paise
    paid_on DATE NOT NULL,
    notes TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_expenses_owner_paid ON expenses(owner_id, paid_on);

-- A bill that comes every month. It only reminds: nothing is ever entered on
-- its own, because a guessed electricity bill would look like a real one.
--
-- Which months are paid is not stored. It is worked out from the expenses of
-- the same name (handlers/bills.go), so correcting or deleting one puts the
-- reminder right by itself. due_day 31 means the last day of a shorter month.
CREATE TABLE monthly_bills (
    id BIGSERIAL PRIMARY KEY,
    owner_id BIGINT NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (name <> ''),
    due_day SMALLINT NOT NULL CHECK (due_day BETWEEN 1 AND 31),
    first_month DATE NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (owner_id, name)
);

-- "Not this month": there was no bill.
CREATE TABLE monthly_bill_skips (
    bill_id BIGINT NOT NULL REFERENCES monthly_bills(id) ON DELETE CASCADE,
    month DATE NOT NULL,
    PRIMARY KEY (bill_id, month)
);

-- Names the owner took off the form's buttons: a one-off typed under Other
-- needn't stay a button. Its expenses keep the name, and typing it again
-- brings the button back.
CREATE TABLE hidden_expense_names (
    owner_id BIGINT NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    PRIMARY KEY (owner_id, name)
);
