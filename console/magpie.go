package main

// Keeping Magpie aligned with the single model actually loaded on the cloud GPU.
// Providers that point at the local address or Tailscale endpoint with real model aliases
// expose only the loaded model (with its spec), or none when no model serves. The fixed-alias
// provider created by the connect dialog (colab-yoga/colab) and switched-off providers are left alone.

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const (
	magpieCLITimeout = 30 * time.Second
	magpieRetryWait  = 30 * time.Second
)

type magpieSpec struct {
	Context      int
	MaxOutput    int
	HasVision    bool
	Vision       bool
	HasReasoning bool
	Reasoning    string
}

type magpieSyncState struct {
	running bool
	dirty   bool
	doneKey string
	errKey  string
	errAt   time.Time
	lastErr string

	// Test hooks; nil uses the live Magpie CLI and providers.json.
	exeFn   func() string
	findFn  func(bases ...string) []MagpieProbe
	execFn  func(exe string, args ...string) ([]byte, error)
	specKey string // tracks which alias+spec was last applied per run so spec updates fire once
}

type magpieSyncResult struct {
	alias     string
	key       string
	doneKey   string
	applied   []string // providers updated to alias (or cleared when alias == "")
	cleared   []string
	err       error
	didMutate bool
}

func magpieSpecFor(m *Model, nCtx int) magpieSpec {
	var sp magpieSpec
	if m != nil && m.Context > 0 {
		sp.Context = m.Context
	} else if nCtx > 0 {
		sp.Context = nCtx
	}
	if m != nil && m.MaxOutput > 0 {
		sp.MaxOutput = m.MaxOutput
	} else if sp.Context > 0 {
		sp.MaxOutput = min(65536, sp.Context/2)
	}
	if m != nil {
		sp.HasVision = true
		if m.Vision != nil {
			sp.Vision = *m.Vision
		} else {
			sp.Vision = m.MMProj
		}
		if m.Reasoning != nil {
			sp.HasReasoning = true
			sp.Reasoning = *m.Reasoning
		}
	}
	return sp
}

func shouldSyncMagpieProvider(p MagpieProbe, localBase string) bool {
	if p.ProviderID == "" || p.Off {
		return false
	}
	if p.ProviderID == agentName {
		return false
	}
	if baseMatches(p.BaseURL, localBase) && slices.Equal(p.Models, []string{localModel}) {
		return false
	}
	return true
}

func parseMagpieSpecs(out []byte, providerID string) []string {
	prefix := providerID + "/"
	var found []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], prefix) {
			continue
		}
		modelID := strings.TrimPrefix(fields[0], prefix)
		if modelID == "" || modelID == "*" || slices.Contains(found, modelID) {
			continue
		}
		found = append(found, modelID)
	}
	return found
}

func magpieDesiredKey(alias string, sp magpieSpec, targets []MagpieProbe) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\x00%d\x00%d\x00%t\x00%t\x00%t\x00%s", alias, sp.Context, sp.MaxOutput, sp.HasVision, sp.Vision, sp.HasReasoning, sp.Reasoning)
	for _, p := range targets {
		fmt.Fprintf(&b, "\x01%s\x00%s\x00%t\x00%t\x00%s", p.ProviderID, p.BaseURL, p.ListOff, p.NoModels, strings.Join(p.Models, "\x02"))
	}
	return b.String()
}

func (a *App) desiredMagpieAlias() (alias string, known bool) {
	if a.connected && a.status != nil && a.status.LLM != nil {
		if a.status.LLM.Online {
			if alias = strings.TrimSpace(a.status.LLM.Alias); alias != "" {
				return alias, true
			}
			return "", false
		}
		return "", true
	}
	if a.access.Llama.OK {
		if alias = strings.TrimSpace(a.access.Llama.Alias); alias != "" {
			return alias, true
		}
		return "", false
	}
	if a.acct.Known && a.acct.LoggedIn && a.acct.Active == 0 && !a.waking {
		return "", true
	}
	return "", false
}

func runMagpieCLI(exe string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), magpieCLITimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return out, nil
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return out, fmt.Errorf("%.160s", last)
	}
	return out, err
}

func filterMagpieTargets(providers []MagpieProbe, localBase string) []MagpieProbe {
	var targets []MagpieProbe
	for _, p := range providers {
		if shouldSyncMagpieProvider(p, localBase) {
			targets = append(targets, p)
		}
	}
	return targets
}

func magpieLabel(p MagpieProbe) string {
	if p.ProviderName != "" {
		return p.ProviderName
	}
	return p.ProviderID
}

func (a *App) syncMagpie() {
	ms := &a.magpieSync
	if a.disableBackground && ms.execFn == nil {
		return
	}
	alias, known := a.desiredMagpieAlias()
	if !known {
		return
	}
	exeFn := ms.exeFn
	if exeFn == nil {
		exeFn = magpieExe
	}
	exe := exeFn()
	if exe == "" {
		return
	}
	findFn := ms.findFn
	if findFn == nil {
		findFn = findMagpies
	}
	local, ts := a.localURL(), a.tsURL.Peek()
	targets := filterMagpieTargets(findFn(local, ts), local)
	if len(targets) == 0 {
		ms.lastErr, ms.errKey = "", ""
		return
	}
	var sp magpieSpec
	if alias != "" {
		sp = magpieSpecFor(a.modelByAlias(alias), a.access.Llama.NCtx)
	}
	key := magpieDesiredKey(alias, sp, targets)
	specSig := fmt.Sprintf("%s\x00%d\x00%d\x00%t\x00%t\x00%t\x00%s", alias, sp.Context, sp.MaxOutput, sp.HasVision, sp.Vision, sp.HasReasoning, sp.Reasoning)
	if ms.running {
		ms.dirty = true
		return
	}
	if key == ms.doneKey && specSig == ms.specKey {
		return
	}
	if key == ms.errKey && a.now().Sub(ms.errAt) < magpieRetryWait {
		return
	}
	execFn := ms.execFn
	if execFn == nil {
		execFn = runMagpieCLI
	}
	ms.running, ms.dirty = true, false
	go func() {
		res := applyMagpieTargets(execFn, findFn, exe, local, ts, targets, alias, sp, key)
		a.apply(func() { a.finishMagpieSync(res, specSig) })
	}()
}

func applyMagpieTargets(
	execFn func(exe string, args ...string) ([]byte, error),
	findFn func(bases ...string) []MagpieProbe,
	exe, local, ts string,
	targets []MagpieProbe,
	alias string,
	sp magpieSpec,
	key string,
) magpieSyncResult {
	res := magpieSyncResult{alias: alias, key: key}
	specsOut, err := execFn(exe, "model", "specs")
	if err != nil {
		res.err = err
		return res
	}
	for _, p := range targets {
		existingSpecs := parseMagpieSpecs(specsOut, p.ProviderID)
		if !p.ListOff {
			_, _ = execFn(exe, "provider", "set", p.ProviderID, "list=off")
			res.didMutate = true
		}
		if alias != "" {
			if !slices.Equal(p.Models, []string{alias}) || p.NoModels {
				if _, err := execFn(exe, "provider", "models", p.ProviderID, alias); err != nil {
					res.err = err
					return res
				}
				res.didMutate = true
				res.applied = append(res.applied, magpieLabel(p))
			}
			if args := magpieSpecArgs(p.ProviderID+"/"+alias, sp); len(args) > 0 {
				if _, err := execFn(exe, args...); err != nil {
					res.err = err
					return res
				}
				res.didMutate = true
			}
			for _, old := range existingSpecs {
				if old != alias {
					_, _ = execFn(exe, "model", "spec", p.ProviderID+"/"+old, "--reset")
					res.didMutate = true
				}
			}
		} else {
			if len(p.Models) > 0 || !p.NoModels {
				if _, err := execFn(exe, "provider", "models", p.ProviderID, "none"); err != nil {
					res.err = err
					return res
				}
				res.didMutate = true
				res.cleared = append(res.cleared, magpieLabel(p))
			}
			for _, old := range existingSpecs {
				_, _ = execFn(exe, "model", "spec", p.ProviderID+"/"+old, "--reset")
				res.didMutate = true
			}
		}
	}
	if res.didMutate {
		magpieProviders.invalidate()
	}
	after := filterMagpieTargets(findFn(local, ts), local)
	res.doneKey = magpieDesiredKey(alias, sp, after)
	return res
}

func magpieSpecArgs(modelRef string, sp magpieSpec) []string {
	args := []string{"model", "spec", modelRef}
	if sp.Context > 0 {
		args = append(args, "--context", fmt.Sprint(sp.Context))
	}
	if sp.MaxOutput > 0 {
		args = append(args, "--output", fmt.Sprint(sp.MaxOutput))
	}
	if sp.HasVision {
		vis := "off"
		if sp.Vision {
			vis = "on"
		}
		args = append(args, "--vision", vis)
	}
	if sp.HasReasoning {
		reason := sp.Reasoning
		if reason == "" {
			reason = "auto"
		}
		args = append(args, "--reasoning", reason)
	}
	if len(args) == 3 {
		return nil
	}
	return args
}

func (a *App) finishMagpieSync(res magpieSyncResult, specSig string) {
	ms := &a.magpieSync
	ms.running = false
	if res.err != nil {
		prev := ms.lastErr
		ms.errKey, ms.errAt, ms.lastErr = res.key, a.now(), shortErr(res.err)
		if ms.lastErr != prev {
			a.logf("同步 Magpie 失败：%s", ms.lastErr)
		}
	} else {
		ms.doneKey, ms.specKey, ms.errKey, ms.lastErr = res.doneKey, specSig, "", ""
		for _, name := range res.applied {
			a.logf("已将 %s 同步到 Magpie（%s）", res.alias, name)
		}
		for _, name := range res.cleared {
			a.logf("已清空 Magpie（%s）的未加载模型", name)
		}
		if res.didMutate && !a.disableBackground {
			a.once("access", a.accessJob())
		}
	}
	if ms.dirty {
		ms.dirty = false
		a.syncMagpie()
	}
}
