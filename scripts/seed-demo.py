#!/usr/bin/env python3
"""
Seed a realistic demo owner for the Hostel app against a local backend.

Two jobs, and they pull in different directions:

  1. Exercise every state the UI can show — all five bed statuses, a bed-less
     stay, a settled move-out, a pending registration, a payment awaiting
     approval. This is what the grid, collections and pending screens need.

  2. Give the Insights page something with a SHAPE. That needs breadth the
     first job does not: ~15 months of history across 20 beds, with tenants
     arriving AND leaving, beds re-let after a gap, and rooms that visibly
     differ from one another. An earlier version covered every state in 9
     stays over 7 months, which drew a flat, monotonically rising chart —
     technically correct and useless for judging whether the charts work.

So the layout below is deliberately uneven. Room 101 is never empty; Room 102
turns over three times on one bed; HSR Room 3 is never let at all. Those
contrasts are the point — a demo where every room performs identically cannot
show you that the per-room table works.

Everything goes through the real HTTP API, so it exercises the same validation
a real user would hit — no direct SQL, no schema coupling.

Amounts are paise (₹1 = 100 paise). Dates are anchored to today, so the states
hold whenever this is run.

    make seed-demo          # seed localhost (fails if the demo owner exists)
    make seed-demo-reset    # delete the demo owner and reseed from scratch

Against a deployed backend, the target and an explicit --remote are both
required — an env var alone is too easy to leave set in a shell:

    HOSTEL_API=https://hostel-backend-k7ar.onrender.com \
      python3 scripts/seed-demo.py --remote

Touches nothing but its own owner. All data in this app is owner-scoped, and
`demo@seed.invalid` cannot collide with a real address, so seeding a deployed
database adds an owner beside the real one rather than touching it. That is
what makes pointing this at production safe in a way that seed-chopra.py's
target never is — see docs/DEPLOYMENT.md, "The live owner account".

Roughly 195 sequential API calls, so expect a minute or two against a remote
backend, more if Render has to cold-start first.
"""

import argparse
import json
import os
import sys
import urllib.error
import urllib.request
from datetime import date, timedelta
from urllib.parse import urlparse

# Defaults to localhost on purpose: the safe target is the one you get by
# forgetting to choose. --remote is what unlocks anything else.
BASE = os.environ.get("HOSTEL_API", "http://localhost:8080").rstrip("/")

# .invalid is reserved by RFC 2606 and can never be a real address, so this
# cannot collide with an account someone actually uses. The first version of
# this script guessed "demo@hostel.local", which turned out to be the owner's
# own login, and then wrote a demo dataset into their real data.
EMAIL = "demo@seed.invalid"

# Overridable because a deployed demo owner is a real login on the public
# internet. "demo1234" is fine on a laptop and a decision worth making
# deliberately anywhere else.
PASSWORD = os.environ.get("HOSTEL_DEMO_PASSWORD", "demo1234")
TENANT_PASSWORD = os.environ.get("HOSTEL_DEMO_TENANT_PASSWORD", "tenant1234")

# Where to tell the user to go afterwards. Printing localhost links after
# seeding a deployed backend is a small lie that wastes a minute every time.
APP = os.environ.get("HOSTEL_APP") or (
    "http://localhost:3000"
    if "localhost" in os.environ.get("HOSTEL_API", "http://localhost:8080")
    or "127.0.0.1" in os.environ.get("HOSTEL_API", "http://localhost:8080")
    else "https://choprahostel.vercel.app"
)

TODAY = date.today()

# How far back the history runs. The Insights page offers 3/6/12-month ranges,
# so the data has to outlast the longest of them or the 12m view is just the
# whole dataset with empty space on the left.
HISTORY_MONTHS = 15


def months_ago(n: int, day: int) -> str:
    """The `day`-th of the month n months back, clamped to a short month."""
    m = TODAY.month - n
    y = TODAY.year
    while m < 1:
        m += 12
        y -= 1
    last = (date(y + (m == 12), (m % 12) + 1, 1) - timedelta(days=1)).day
    return date(y, m, min(day, last)).isoformat()


def this_month(day: int) -> str:
    """The `day`-th of this month, or today when that hasn't come yet."""
    return TODAY.replace(day=min(day, TODAY.day)).isoformat()


def days_ago(n: int) -> str:
    return (TODAY - timedelta(days=n)).isoformat()


LOCAL_HOSTS = {"localhost", "127.0.0.1", "::1", "[::1]", "0.0.0.0"}


def is_local(url: str) -> bool:
    return (urlparse(url).hostname or "") in LOCAL_HOSTS


def require_intent(remote_flag: bool) -> None:
    """Refuse to write to a deployed backend unless it was asked for twice.

    HOSTEL_API alone is not enough. An env var persists for a whole shell
    session, so `export HOSTEL_API=...` followed an hour later by an absent
    minded `make seed-demo` is a plausible way to fill a production database
    with fiction. The flag has to be typed on the command that does it.
    """
    if is_local(BASE):
        if remote_flag:
            print(f"note: --remote passed but {BASE} is local; nothing to unlock.\n")
        return

    if not remote_flag:
        raise SystemExit(
            f"\n✗ Refusing to seed a non-local backend without --remote.\n"
            f"  Target: {BASE}\n\n"
            f"  This writes ~260 rows of fiction. If that is what you want:\n"
            f"    HOSTEL_API={BASE} python3 scripts/seed-demo.py --remote\n"
        )

    print(f"→ seeding REMOTE backend {BASE}")
    if PASSWORD == "demo1234":
        # Not fatal: a guessable demo login is a legitimate choice when the
        # point is to hand the credentials out. It should be a choice, though.
        print("  ! demo owner password is the default 'demo1234' — this will be a\n"
              "    working login on a public site. Set HOSTEL_DEMO_PASSWORD to change it.")
    print()


_step = 0


def progress(msg: str) -> None:
    """Remote runs take a minute or two; silence for that long reads as a hang."""
    global _step
    _step += 1
    print(f"  [{_step:>2}] {msg}", flush=True)


def call(method, path, body=None, token=None):
    req = urllib.request.Request(
        BASE + path,
        method=method,
        data=json.dumps(body).encode() if body is not None else None,
        headers={"Content-Type": "application/json",
                 **({"Authorization": f"Bearer {token}"} if token else {})},
    )
    try:
        with urllib.request.urlopen(req) as r:
            raw = r.read()
            return json.loads(raw) if raw else None
    except urllib.error.HTTPError as e:
        detail = e.read().decode()
        hint = ""
        if path == "/auth/signup" and e.code == 409:
            if is_local(BASE):
                hint = ("\n  The seed owner already exists. This script never reuses an\n"
                        "  account — `make seed-demo-reset` deletes owner "
                        f"'{EMAIL}' and reseeds.")
            else:
                # seed-demo-reset is pinned to the local DB on purpose, so the
                # remote teardown is a deliberate one-liner rather than a target.
                hint = ("\n  The seed owner already exists on this backend. Clearing it is\n"
                        "  a manual step by design — against the deployed database:\n\n"
                        "    psql \"$NEON_URL\" -c \"DELETE FROM owners WHERE email "
                        f"= '{EMAIL}';\"\n\n"
                        "  That cascades to its sites, tenants, stays and payments, and\n"
                        "  touches no other owner.")
        raise SystemExit(f"\n✗ {method} {path} → {e.code}\n  {detail}{hint}\n")
    except urllib.error.URLError as e:
        raise SystemExit(f"\n✗ Cannot reach {BASE} — is the backend running?\n  {e}\n")


# ── Layout ────────────────────────────────────────────────────────────────────
#
# Bunk beds are named the way the real hostel names them — "1L"/"1U" for the
# lower and upper of bunk frame 1 — so the demo exercises the same convention
# production uses. See scripts/seed-chopra.py.
LAYOUT = [
    ("Sunrise PG — Koramangala", "5th Block, Koramangala, Bengaluru", "Kora", [
        ("Room 101", 1, ["1L", "1U"]),
        ("Room 102", 1, ["1L", "1U"]),
        ("Room 103", 1, ["1L", "1U", "2"]),
        ("Room 201", 2, ["1L", "1U", "2"]),
        ("Room 202", 2, ["1L", "1U"]),
    ]),
    ("Sunrise PG — HSR Layout", "Sector 2, HSR Layout, Bengaluru", "HSR", [
        ("Room 1", 0, ["1L", "1U"]),
        ("Room 2", 0, ["1L", "1U", "2"]),
        ("Room 3", 1, ["1L", "1U", "2"]),
    ]),
]

# ── The history ───────────────────────────────────────────────────────────────
#
# One row per stay. `start` and `end` are months-ago; end=None means ongoing.
#
# ORDER MATTERS for any bed that appears twice: the API refuses a second active
# stay on an occupied bed, so a bed being re-let must have its earlier stay
# created and ended before the next one starts. Rows are listed oldest-first per
# bed for exactly that reason.
#
# `pattern` drives payments:
#   ontime      — every cycle paid, a day after it falls due
#   late        — every cycle paid, but ~12 days late (clean balance, ugly habit)
#   arrears:N   — stops paying N cycles before now  → overdue, red
#   partial     — all but the last cycle, then a part payment → yellow
#   upfront:N   — N cycles paid in one go on day one → in credit
#   none        — never paid a rupee
#
# `anchor` is the day of the month the stay starts, which is also the day its
# rent falls due. Mostly the 1st so the current month is always billed whatever
# day this is run; a few later ones exist to make the collections list realistic.
STAYS = [
    # ── Room 101: never empty. The room that makes the others look bad. ──────
    ("Anjali Menon",    "9845110001", "Kora/Room 101/1L", 850000, 1700000, 14, None, "ontime", 1),
    ("Vikram Rao",      "9845110002", "Kora/Room 101/1U", 850000, 1700000, 13, None, "late",   1),

    # ── Room 102/1L: three tenants in fifteen months. High churn, gaps. ──────
    ("Rahul Pillai",    "9845110003", "Kora/Room 102/1L", 800000, 1600000, 15,   11, "ontime", 1),
    ("Farhan Sheikh",   "9845110004", "Kora/Room 102/1L", 820000, 1640000, 10,    5, "ontime", 1),
    ("Aditya Bose",     "9845110005", "Kora/Room 102/1L", 850000, 1700000,  4, None, "ontime", 1),
    # 102/1U sat empty for a year before anyone took it.
    ("Nikhil Verma",    "9845110006", "Kora/Room 102/1U", 850000, 1700000,  2, None, "ontime", 1),

    # ── Room 103: only filled recently, and one bed still empty. ─────────────
    ("Rohit Nair",      "9845110007", "Kora/Room 103/1L", 780000, 1560000,  6, None, "late",   5),
    ("Kabir Shah",      "9845110008", "Kora/Room 103/1U", 780000, 1560000,  3, None, "partial", 1),

    # ── Room 201: the awkward cases live here. ───────────────────────────────
    ("Arjun Nair",      "9845110009", "Kora/Room 201/1L", 800000, 1600000,  3, None, "ontime", 1),
    ("Karthik Menon",   "9845110010", "Kora/Room 201/2",  850000, 1700000,  4, None, "upfront:7", 1),

    # ── Room 202: one long overdue tenant, one settled departure. ────────────
    ("Sneha Iyer",      "9845110011", "Kora/Room 202/1L", 900000, 1800000, 15, None, "arrears:3", 1),
    ("Ravi Kumar",      "9845110012", "Kora/Room 202/1U", 800000, 1600000, 12,    7, "ontime", 1),

    # ── HSR Room 2: one steady, one who left a gap behind them. ──────────────
    ("Sanjay Gupta",    "9845110013", "HSR/Room 2/1L",    720000, 1440000,  8, None, "ontime", 1),
    ("Imran Qureshi",   "9845110014", "HSR/Room 2/1U",    720000, 1440000,  7,    3, "ontime", 1),

    # ── The dip. These two leave within a month of each other and nobody
    # replaces them, which is the only reason the occupancy line falls instead
    # of climbing all the way. Without a fall there is nothing to prove the
    # chart is reading the data rather than drawing a ramp.
    ("Manish Tiwari",   "9845110019", "HSR/Room 2/2",     700000, 1400000, 13,    8, "ontime", 1),
    ("Gaurav Rane",     "9845110020", "Kora/Room 103/2",  780000, 1560000, 12,    8, "ontime", 1),

    # The whole of HSR Room 3 is never let. It is the control: three beds, fifteen months, zero rupees. If it does not show
    # up on the Insights table at 0%, the table is hiding the finding.
]


def main():
    ap = argparse.ArgumentParser(description="Seed demo data for the Hostel app.")
    ap.add_argument("--remote", action="store_true",
                    help="permit a non-localhost HOSTEL_API target")
    args = ap.parse_args()
    require_intent(args.remote)

    # ── Owner ────────────────────────────────────────────────────────────────
    # Deliberately no "if signup fails, log in instead" fallback. That made a
    # collision with a real account look identical to a re-run, and the script
    # happily appended fake tenants to someone's live data. If the owner
    # already exists, stop and let a human decide.
    auth = call("POST", "/auth/signup", {
        "name": "Rahul Shetty", "email": EMAIL,
        "password": PASSWORD, "phone": "9845012345",
    })
    tok = auth["token"]
    owner_id = auth["owner"]["id"]
    progress(f"owner #{owner_id} ({EMAIL})")

    def api(method, path, body=None):
        return call(method, path, body, tok)

    # ── Sites, rooms, beds ───────────────────────────────────────────────────
    beds = {}
    site_ids = {}
    for site_name, address, short, rooms in LAYOUT:
        site = api("POST", "/api/sites", {"name": site_name, "address": address})
        site_ids[short] = site["id"]
        for room_name, floor, bed_names in rooms:
            room = api("POST", f"/api/sites/{site['id']}/rooms",
                       {"name": room_name, "floor": floor})
            for bed_name in bed_names:
                bed = api("POST", f"/api/sites/{site['id']}/rooms/{room['id']}/beds",
                          {"name": bed_name})
                beds[f"{short}/{room_name}/{bed_name}"] = bed["id"]
    progress(f"{len(LAYOUT)} sites, {len(beds)} beds")

    def tenant(name, phone, **extra):
        return api("POST", "/api/tenants", {"name": name, "phone": phone, **extra})

    def stay(t, bed_key, rent, deposit, start, cycle="monthly"):
        return api("POST", "/api/stays", {
            "tenant_id": t["id"],
            "bed_id": beds[bed_key] if bed_key else None,
            "rent_amount": rent, "deposit_amount": deposit,
            "rent_cycle": cycle, "start_date": start,
        })

    # `kind` here is how the money arrived (the API's payment_type); `purpose`
    # is what it was for (the API's kind). The names predate the second one.
    #
    # A payment the history dates after today has not happened yet, and the
    # server refuses it, so it is skipped: early in the month a late payer has
    # simply not paid this month's rent. (Paying every cycle a few days after
    # its rent day broke the seed on the 1st–12th of every month.)
    def pay(s, amount, when, kind="cash", notes=None, purpose="rent"):
        if when > TODAY.isoformat():
            return None
        return api("POST", f"/api/stays/{s['id']}/payments", {
            "amount": amount, "payment_type": kind, "kind": purpose,
            "payment_date": when, "notes": notes,
        })

    # ── The history ──────────────────────────────────────────────────────────
    #
    # Cycles run from the month the stay began to the month it ended (or to
    # this month). Paying a cycle a day or twelve days after it falls due makes
    # no difference to the balance, but it is what puts a spread of
    # "last payment" dates on the collections screen.
    workplaces = ["Infosys", "Flipkart", "Practo", "Razorpay", "Swiggy",
                  "Zerodha", "Cred", "TCS", "Amazon", "Zoho"]
    made = []

    for i, (name, phone, bed_key, rent, deposit, start_n, end_n, pattern, anchor) in enumerate(STAYS):
        progress(f"{name} — {bed_key.split('/', 1)[1]}, {pattern}")
        t = tenant(name, phone, workplace=workplaces[i % len(workplaces)])
        s = stay(t, bed_key, rent, deposit, months_ago(start_n, anchor))

        # The deposit as money received on move-in day. Since migration 007 a
        # settlement refunds only deposit PAYMENTS, not the agreed term — so
        # without this every demo stay would read "₹X agreed · ₹0 received".
        # Deepa (bed-less) and Meera (approved from the queue) below are left
        # agreed-but-unpaid on purpose, so the demo shows that case too.
        if deposit:
            pay(s, deposit, months_ago(start_n, anchor), "cash",
                "Deposit at move-in", purpose="deposit")

        last_n = end_n if end_n is not None else 0
        cycles = list(range(start_n, last_n - 1, -1))

        if pattern == "ontime":
            for n in cycles:
                pay(s, rent, months_ago(n, min(anchor + 1, 28)), "online")
        elif pattern == "late":
            for n in cycles:
                pay(s, rent, months_ago(n, min(anchor + 12, 28)), "cash", "Paid late")
        elif pattern.startswith("arrears:"):
            behind = int(pattern.split(":")[1])
            for n in cycles[:max(0, len(cycles) - behind)]:
                pay(s, rent, months_ago(n, min(anchor + 1, 28)), "cash")
        elif pattern == "partial":
            for n in cycles[:-1]:
                pay(s, rent, months_ago(n, min(anchor + 1, 28)), "online")
            pay(s, rent // 2, days_ago(4), "cash", "Part payment — rest on salary day")
        elif pattern.startswith("upfront:"):
            n_cycles = int(pattern.split(":")[1])
            pay(s, rent * n_cycles, months_ago(start_n, min(anchor + 1, 28)),
                "online", f"{n_cycles} months paid up front")
        elif pattern == "none":
            pass

        if end_n is not None:
            api("PUT", f"/api/stays/{s['id']}", {"end_date": months_ago(end_n, 28)})

        made.append((name, s))
    progress(f"{len(made)} stays across {HISTORY_MONTHS} months")

    by_name = dict(made)

    # ── The states that are not just a payment pattern ───────────────────────
    progress("notice, weekly cycle, bed-less stay, settlement, pending queue")

    # VACATING SOON: notice given, still in the bed.
    api("PUT", f"/api/stays/{by_name['Arjun Nair']['id']}", {"notice_date": days_ago(9)})

    # WEEKLY cycle, running behind — the grid's only non-monthly stay.
    t = tenant("Priya Deshpande", "9845110015", workplace="Swiggy")
    s = stay(t, "Kora/Room 201/1U", 200000, 400000, days_ago(42), cycle="weekly")
    for w in range(6, 1, -1):
        pay(s, 200000, days_ago(w * 7), "cash", "Weekly rent")

    # BED-LESS: approved, awaiting a room. Bills rent, occupies nothing — the
    # case that would otherwise inflate the occupancy chart.
    t = tenant("Deepa Krishnan", "9845110016", workplace="Byju's")
    stay(t, None, 750000, 1500000, days_ago(20))

    # SETTLED: Ravi moved out seven months ago with a deduction. The settlement
    # is recorded against the stay the history loop already ended.
    ravi = by_name["Ravi Kumar"]

    def settle(s, ended, deductions=(), keep_deposit=False, notes=None):
        """Settle the way the move-out sheet does. keep_deposit: left without notice."""
        preview = api("GET", f"/api/stays/{s['id']}/settlement-preview?end_date={ended}")
        adjustments = [{"label": label, "amount_paise": -amount} for label, amount in deductions]
        refund = (preview["deposit_paise"] + preview["advance_paise"]
                  - max(preview["dues_paise"], 0) - sum(a for _, a in deductions))
        if keep_deposit and refund > 0:
            adjustments.append({"label": "Deposit kept: no notice", "amount_paise": -refund})
            refund = 0
        api("POST", f"/api/stays/{s['id']}/settlement", {
            "adjustments": adjustments, "notes": notes,
            "refund_paise": refund, "end_date": ended,
        })

    settle(ravi, months_ago(7, 28), [("Damaged study chair", 120000)],
           notes="Settled in cash at handover. Keys returned.")
    # The earlier leavers, some with notice and some without, so past months
    # have deposits kept and returned too. Gaurav stays ended but not settled.
    settle(by_name["Rahul Pillai"], months_ago(11, 28))
    settle(by_name["Farhan Sheikh"], months_ago(5, 28), keep_deposit=True)
    settle(by_name["Imran Qureshi"], months_ago(3, 28))
    settle(by_name["Manish Tiwari"], months_ago(8, 28), keep_deposit=True)

    # THIS MONTH'S MONEY, in every shape that makes the Insights views differ
    # (owner, Dec 2026): late rent, rent paid ahead, a new deposit, a deposit
    # that covered unpaid rent, one kept for no notice and one given back.
    progress("this month: late rent, a new tenant, three move-outs")

    def move_in(name, phone, bed_key, rent, deposit, start_n):
        s = stay(tenant(name, phone), bed_key, rent, deposit, months_ago(start_n, 1))
        pay(s, deposit, months_ago(start_n, 1), "cash", "Deposit at move-in", purpose="deposit")
        return s

    # Paid last month's rent this month, with half of this month's.
    s = move_in("Omkar Jadhav", "9845110021", "HSR/Room 1/1U", 700000, 300000, 4)
    for n in (4, 3, 2):
        pay(s, 700000, months_ago(n, 3), "online")
    pay(s, 1050000, this_month(3), "online", "Last month and half of this one")

    # New this month: a deposit, and two months' rent together.
    s = move_in("Tejas Kulkarni", "9845110022", "HSR/Room 2/1U", 720000, 300000, 0)
    pay(s, 1440000, this_month(2), "online", "This month and next")

    # Left without paying this month's rent. The deposit covers part of it.
    s = move_in("Suresh Patil", "9845110023", "Kora/Room 103/2", 780000, 300000, 5)
    for n in range(5, 0, -1):
        pay(s, 780000, months_ago(n, 4), "cash")
    settle(s, this_month(14), notes="Left owing the rest of the month.")

    # Rent all paid, left without notice: the deposit is kept.
    s = move_in("Faizan Ali", "9845110024", "HSR/Room 2/2", 700000, 350000, 3)
    for n in range(3, -1, -1):
        pay(s, 700000, months_ago(n, 2), "online")
    settle(s, this_month(20), keep_deposit=True)

    # Gave notice: the deposit goes back, less a lost key.
    s = move_in("Harsh Jain", "9845110025", "Kora/Room 202/1U", 800000, 350000, 6)
    for n in range(6, -1, -1):
        pay(s, 800000, months_ago(n, 2), "online")
    api("PUT", f"/api/stays/{s['id']}", {"notice_date": months_ago(1, 1)})
    settle(s, this_month(24), [("Lost key", 20000)])

    # Public registration requires the front of an ID (PR #38). The server
    # checks only that the reference is a key it could have issued, not that
    # the file exists, so the demo uses a well-formed key and uploads nothing.
    # The ID link on these two tenants opens nothing, which is fine for a demo.
    demo_id = "public/de000000000000000000000000000000.jpg"
    # Registering means agreeing to the house rules; the server takes only the
    # current version (backend/internal/handlers/rules.go).
    rules = "2026-10-28"

    # PENDING REGISTRATION: waiting in the approval queue.
    call("POST", f"/public/register/{owner_id}", {
        "name": "Nikhil Joshi", "phone": "9845110017",
        "email": "nikhil@example.com", "password": TENANT_PASSWORD,
        "workplace": "Amazon", "address": "Indore, MP",
        "emergency_contact_name": "Anita Joshi",
        "emergency_contact_phone": "9847110017",
        "aadhaar_number": "987654321098",
        "id_proof_front_url": demo_id, "rules_version": rules,
    })

    # PENDING PAYMENT: registered, approved into a bed, then submits a proof.
    # Her payment stays unapproved, so HSR Room 1 reads ₹0 collected on the
    # insights table despite being occupied — which is correct, and worth
    # having in the demo.
    call("POST", f"/public/register/{owner_id}", {
        "name": "Meera Pillai", "phone": "9845110018",
        "password": TENANT_PASSWORD, "workplace": "Cred",
        "emergency_contact_name": "Suresh Pillai",
        "emergency_contact_phone": "9847110018",
        "id_proof_front_url": demo_id, "rules_version": rules,
    })
    pending = api("GET", "/api/tenants?pending=true")
    meera = next(x for x in pending if x["name"] == "Meera Pillai")
    # Approving only approves; the stay is its own call, as in the app.
    api("POST", f"/api/tenants/{meera['id']}/approve", {})
    stay(meera, "HSR/Room 1/1L", 700000, 1400000, months_ago(2, 1))
    t_auth = call("POST", "/tenant-auth/login",
                  {"phone": "9845110018", "password": TENANT_PASSWORD})
    t_stays = call("GET", "/tenant/stays", token=t_auth["token"])
    call("POST", f"/tenant/stays/{t_stays[0]['id']}/payments",
         {"amount": 700000, "payment_type": "online",
          "notes": "Paid by UPI this morning — screenshot to follow"},
         token=t_auth["token"])

    # EXPENSES, for Insights -> After expenses. Eight months of running costs
    # with one left blank, so "no expenses entered" shows, and painting
    # typed in under Other.
    #
    # Due days hang off today, so whenever this runs one bill is late
    # (electricity) and one is due in the next few days (wages).
    progress("expenses and monthly bills")

    def spend(name, amount, when, notes=None, due=None):
        if when > TODAY.isoformat():
            return
        api("POST", "/api/expenses", {
            "name": name, "amount": amount, "paid_on": when, "notes": notes,
            **({"monthly": True, "due_day": due} if due else {}),
        })

    def monthly(name, last_due, amounts, notes=None):
        """One bill a month, newest first, back from the last one paid."""
        n = (TODAY.year - last_due.year) * 12 + TODAY.month - last_due.month
        rows = [(months_ago(n + i, last_due.day), a) for i, a in enumerate(amounts) if a]
        for i, (when, amount) in enumerate(reversed(rows)):
            spend(name, amount, when, notes, due=last_due.day if i == len(rows) - 1 else None)

    def a_month_before(d):
        return (d.replace(day=1) - timedelta(days=1)).replace(day=min(d.day, 28))

    monthly("Electricity", a_month_before(TODAY - timedelta(days=8)),
            [1640000, 1515000, None, 1890000, 2130000, 1985000, 1720000])
    monthly("Staff", a_month_before(TODAY + timedelta(days=3)),
            [2400000, 2400000, None, 2400000, 2200000, 2200000, 2200000], "Caretaker and cook")
    for n in (0, 1, 3, 4, 5, 6):
        spend("Cleaning", 350000, months_ago(n, 6), "Bathrooms, twice a week")
        spend("Water", 90000, months_ago(n, 4), "Two tankers")
        spend("Internet", 90000, months_ago(n, 5))
    spend("Painting", 3800000, months_ago(3, 12), "3 rooms")
    spend("Painting", 2400000, months_ago(1, 21), "Ground floor")

    total_beds = len(beds)
    print(f"""
Seeded. Nothing else in the database was touched — data is owner-scoped,
so this owner sees only what was just created.

  Backend  {BASE}

  Owner    {EMAIL} / {PASSWORD}
           {APP}/login
  Tenant   9845110018 / {TENANT_PASSWORD}
           {APP}/my/login
  Public   {APP}/register/{owner_id}

  {len(STAYS) + 8} stays across 2 sites and {total_beds} beds, {HISTORY_MONTHS} months of history.

  Grid states: paid, partial, overdue, vacating soon, vacant, plus a
  bed-less stay, settled move-outs, 1 pending registration and 1 payment
  awaiting approval.

  Insights: occupancy climbs, dips as tenants leave, and recovers. Room 101
  is never empty; Room 102/1L turns over three times; HSR Room 3 is never
  let at all and should read 0% on the per-room table.

  All money: this month has late rent, rent paid ahead, a new deposit, two
  deposits kept, and one given back less a lost key.

  After expenses: what was spent, painting twice, a month with nothing entered,
  one monthly bill late and one due in the next few days.
""")


if __name__ == "__main__":
    main()
