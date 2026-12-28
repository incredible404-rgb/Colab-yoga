package main

import (
	"reflect"
	"slices"
	"time"
)

// Owned by the UI thread. A change while auth_status runs supersedes its
// reply and queues one fresh read, including across sign-out and rebind.
type accountPoll struct {
	last           time.Time
	busy, again    bool
	failures       int
	usingLedger    bool
	ignoreThrough  time.Time
	previousKeeper string
}

func (a *App) requestAccount() {
	if a.disableBackground {
		return
	}
	if a.account.busy {
		a.account.again = true
		return
	}
	a.account.last = a.now()
	a.account.busy = true
	go a.refreshAccount()
}

func (a *App) refreshAccount() {
	m, err := a.bridge.RunJSON(75*time.Second, "auth_status")
	a.applyIf(func() bool {
		a.account.busy = false
		if a.account.again {
			a.account.again = false
			a.requestAccount()
			return false
		}
		if err != nil {
			a.account.failures++
			a.updateTray()
			a.logf("查询 Colab 账号失败：%s", shortErr(err))
			return true
		}
		return a.applyAccountResult(m)
	})
}

func (a *App) forgetBalance() {
	a.ledger = Ledger{}
	if a.keeper.Alive {
		a.account.previousKeeper = a.keeper.Endpoint
	}
	a.account.ignoreThrough = a.now()
	a.account.usingLedger = false
	a.account.failures = 0
}

func (a *App) applyAccountResult(m map[string]any) bool {
	acct, perr := parseAccount(m)
	if perr != "" {
		a.account.failures++
		if reauth, _ := m["reauth_required"].(bool); reauth {
			a.acct.Known, a.acct.LoggedIn = true, false
			a.forgetBalance()
		}
		a.updateTray()
		a.logf("查询 Colab 账号失败：%s", perr)
		return true
	}
	now := a.now()
	wasUnconfirmed := a.billingUnconfirmed()
	old, balance, live, caption := a.acct, a.balance(), a.ledgerLive(now), a.balanceStamp(now)
	if !acct.LoggedIn || old.Email != "" && old.Email != acct.Email {
		a.forgetBalance()
	}
	a.acct, a.acctAt = acct, now
	url := a.serverURL
	if !a.waking && !a.releasing && isRuntime(a.serverURL) && acct.LoggedIn {
		switch {
		case num(m, "active_assignments", -1) == 0 && acct.Endpoint == "":
			a.retireRuntime()
		case old.Endpoint != "" && acct.Endpoint != "" && old.Endpoint != acct.Endpoint:
			a.setServerURL("", false)
			a.lastDiscover = time.Time{}
		}
	}
	dropped := a.dropForeignLedger()
	a.account.failures = 0
	settled := a.releaseErr != "" && acct.LoggedIn && acct.Active == 0 // asked after the release: nothing is left
	if settled {
		a.releaseErr = ""
	}
	if old.Active > 0 && acct.Active == 0 {
		a.access = Access{}
		a.accessEpoch++
	}
	a.refreshMagpiePlugin()
	if url == a.serverURL && !dropped && !settled && wasUnconfirmed == a.billingUnconfirmed() &&
		balance == a.balance() && live == a.ledgerLive(now) && caption == a.balanceStamp(now) && reflect.DeepEqual(old, acct) {
		return false
	}
	a.updateTray()
	return true
}

// A cached zero cannot confirm that a release has finished.
func (a *App) billingUnconfirmed() bool {
	return !a.acct.Known || !a.acct.LoggedIn || a.account.failures > 0 && !a.keeperBilling(a.now())
}

// A timestamp without a signed-in account is usable only until the first
// answer from auth_status. A transient failure never erases a good reading.
func (a *App) balanceStamp(now time.Time) string {
	if !a.acct.Known {
		if !a.ledger.CheckedAt.IsZero() {
			return a.ledger.CheckedAt.Format("15:04") + " 读到的余额"
		}
		return ""
	}
	at := a.acctAt
	if a.ledger.CheckedAt.After(at) {
		at = a.ledger.CheckedAt
	}
	if a.acct.LoggedIn && a.account.failures >= 2 && !at.IsZero() && now.Sub(at) > 5*time.Minute {
		return at.Format("15:04") + " 读到的余额"
	}
	return ""
}

func (a *App) keeperBilling(now time.Time) bool {
	return a.keeper.Alive && !a.ledger.CheckedAt.IsZero() && now.Sub(a.ledger.CheckedAt) < ledgerStale && (!a.acct.Known || a.acct.LoggedIn)
}

func (a *App) accountInterval(hidden bool) time.Duration {
	switch {
	case a.acct.Active == 0 && hidden:
		return 5 * time.Minute
	case a.acct.Active == 0:
		return 80 * time.Second
	case a.account.usingLedger:
		return 10 * time.Minute
	case hidden || !a.connected:
		return 80 * time.Second
	default:
		return 40 * time.Second
	}
}

func (a *App) accountDue(hidden bool, previousActive int) bool {
	now := a.now()
	fresh := a.keeperBilling(now)
	expired := a.account.usingLedger && !fresh
	a.account.usingLedger = fresh
	return previousActive != a.acct.Active || expired || !a.account.busy && now.Sub(a.account.last) >= a.accountInterval(hidden)
}

// A keeper can keep writing with the previous credentials after a rebind.
// An empty list alone proves nothing: a new machine may beat auth_status.
func (a *App) foreignKeeper() bool {
	ep := a.keeper.Endpoint
	if !a.keeper.Alive || ep == "" {
		return false
	}
	if ep == a.acct.Endpoint || slices.Contains(a.acct.OtherEndpoints, ep) {
		return false
	}
	return ep == a.account.previousKeeper || a.acct.Known && (a.acct.Endpoint != "" || len(a.acct.OtherEndpoints) > 0)
}

// Either identity can arrive after the ledger, including on a hot swap.
func (a *App) dropForeignLedger() bool {
	if !a.foreignKeeper() {
		return false
	}
	changed := !a.ledger.CheckedAt.IsZero()
	a.ledger = Ledger{}
	a.account.usingLedger = false
	return changed
}

func (a *App) acceptLedger(ledger Ledger) bool {
	if a.acct.Known && !a.acct.LoggedIn || !ledger.CheckedAt.After(a.account.ignoreThrough) || a.foreignKeeper() {
		ledger = Ledger{}
	}
	now := a.now()
	old, balance, live, stamp := a.ledger, a.balance(), a.ledgerLive(now), a.balanceStamp(now)
	active, burn := a.acct.Active, a.acct.Burn
	a.ledger = ledger
	// Only these three fields come from the keeper. Identity, endpoints and
	// expiry lots are from the last account request. A newer release wins.
	if a.acct.LoggedIn && a.keeperBilling(now) && ledger.CheckedAt.After(a.acctAt) && ledger.CheckedAt.After(a.gotAt) {
		a.acct.Active, a.acct.Burn, a.acct.Balance = ledger.Active, ledger.OfficialRate, ledger.Balance
		a.acctAt = ledger.CheckedAt
		if active > 0 && ledger.Active == 0 && !a.waking && !a.releasing && isRuntime(a.serverURL) {
			a.retireRuntime()
		}
	}
	if active > 0 && a.acct.Active == 0 {
		a.releaseErr = ""
		a.access = Access{}
		a.accessEpoch++
		a.refreshMagpiePlugin()
	}
	old.CheckedAt = ledger.CheckedAt
	if active == a.acct.Active && burn == a.acct.Burn && balance == a.balance() && live == a.ledgerLive(now) && stamp == a.balanceStamp(now) && reflect.DeepEqual(old, ledger) {
		return false
	}
	a.updateTray()
	return true
}
