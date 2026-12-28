package main

// The model list is whatever colab_kernel_runners.json holds (exported by
// colab-gpu-llm-service's colab_kernel.py): one entry per model, keyed by its slug, with the
// `alias` llama-server reports and the shard `files` whose sizes add up to the download.
// An entry may carry a display `name`, `tags` and a `note`; without them the model shows
// its alias and the summed size, and `base` the original model it was made from: versions of
// one original are shown together. The console knows no model of its own.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Model is a colab_kernel LLM the console can run on :8081.
type Model struct {
	ID, Name, Alias string
	Engine          string // "llamacpp" or "strata"; "" when omitted by older runners
	SizeGB          float64
	Tags            []string
	Note            string
	Base            string // the original model's repository; "" when nobody knows
	Added           bool   // from a link: removing it forgets it, where another can be put back
	Context         int    // optional runner context tokens (for Magpie specs)
	MaxOutput       int    // optional runner max output tokens (for Magpie specs)
	Vision          *bool  // optional explicit vision flag; nil falls back to MMProj
	MMProj          bool   // derived from files[].role == "mmproj"
	Reasoning       *string // optional Magpie reasoning levels ("" means none/auto)
}

func (m Model) engineLabel() string {
	switch m.Engine {
	case "llamacpp":
		return "llama.cpp"
	case "strata":
		return "Strata"
	}
	return m.Engine
}

// Runner is what the console reads from one runners entry. The entry's script (`code`,
// which holds API keys) is only searched for the Tailscale service host, never kept.
type Runner struct {
	ID, Alias, Title string
	Engine           string
	Name, Note, Base string
	Tags             []string
	SizeBytes        float64
	FQDN             string
	Added            bool
	Context          int
	MaxOutput        int
	Vision           *bool
	MMProj           bool
	Reasoning        *string
}

var (
	serviceFQDNRe = regexp.MustCompile(`SERVICE_FQDN\s*=\s*["']([A-Za-z0-9.-]+\.ts\.net)["']`)
	anyTsNetRe    = regexp.MustCompile(`\b((?:[a-z0-9-]+\.)+ts\.net)\b`)
)

// fqdnIn is the Tailscale Service host in a runner script: SERVICE_FQDN when the script
// names it, else the first *.ts.net host in the text.
func fqdnIn(code string) string {
	if m := serviceFQDNRe.FindStringSubmatch(code); m != nil {
		return m[1]
	}
	if m := anyTsNetRe.FindStringSubmatch(code); m != nil {
		return m[1]
	}
	return ""
}

// readRunners parses the runners file in file order. An entry that is not an object is
// skipped; a file that is not a JSON object is an error.
func readRunners(path string) ([]Runner, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseRunners(data)
}

func parseRunners(data []byte) ([]Runner, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("runners file is not a JSON object")
	}
	var out []Runner
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyTok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		var e struct {
			Slug      string   `json:"slug"`
			Engine    string   `json:"engine"`
			Alias     string   `json:"alias"`
			Title     string   `json:"title"`
			Name      string   `json:"name"`
			Note      string   `json:"note"`
			Tags      []string `json:"tags"`
			Code      string   `json:"code"`
			Base      string   `json:"base"`
			Added     bool     `json:"added"`
			Context   int      `json:"context"`
			MaxOutput int      `json:"max_output"`
			Vision    *bool    `json:"vision"`
			Reasoning *string  `json:"reasoning"`
			Files     []struct {
				Size float64 `json:"size"`
				Role string  `json:"role"`
			} `json:"files"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		r := Runner{ID: strings.TrimSpace(e.Slug), Engine: strings.TrimSpace(e.Engine), Alias: strings.TrimSpace(e.Alias), Title: e.Title,
			Name: strings.TrimSpace(e.Name), Note: e.Note, Base: strings.TrimSpace(e.Base), Tags: e.Tags, FQDN: fqdnIn(e.Code), Added: e.Added,
			Context: e.Context, MaxOutput: e.MaxOutput, Vision: e.Vision, Reasoning: e.Reasoning}
		if r.ID == "" {
			r.ID = strings.TrimSpace(key)
		}
		if r.ID == "" {
			continue
		}
		for _, file := range e.Files {
			r.SizeBytes += file.Size
			if file.Role == "mmproj" {
				r.MMProj = true
			}
		}
		out = append(out, r)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, fmt.Errorf("incomplete runners file")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing data in runners file")
	}
	return out, nil
}

// catalogFrom is the model list for these runners: an entry's own name, tags and note when
// it has them, else its alias; the size is summed from its files. Versions of one original
// stand next to each other, where the first of them is in the file.
func catalogFrom(runners []Runner) []Model {
	var out []Model
	for _, r := range runners {
		m := Model{ID: r.ID, Engine: r.Engine, Name: r.Name, Alias: r.Alias, SizeGB: r.SizeBytes / 1e9, Tags: r.Tags, Note: r.Note, Base: r.Base, Added: r.Added,
			Context: r.Context, MaxOutput: r.MaxOutput, Vision: r.Vision, MMProj: r.MMProj, Reasoning: r.Reasoning}
		if m.Name == "" {
			m.Name = r.Alias
		}
		if m.Name == "" {
			m.Name = r.ID
		}
		out = append(out, m)
	}
	var together []Model
	for _, g := range groupModels(out) {
		together = append(together, g.Models...)
	}
	return together
}

// modelGroup is the versions of one original model: its quantisations and fine-tunes.
type modelGroup struct {
	Key, Name string
	Models    []Model
}

// groupModels puts the models of one original together, in the order the originals first
// appear. A model of an unknown original is a group by itself.
func groupModels(models []Model) []modelGroup {
	var out []modelGroup
	at := map[string]int{}
	for _, m := range models {
		key := strings.ToLower(m.Base)
		if key == "" {
			key = " " + m.ID // no repository has a space in its name
		}
		i, known := at[key]
		if !known {
			i = len(out)
			at[key] = i
			name := m.Base[strings.LastIndex(m.Base, "/")+1:]
			out = append(out, modelGroup{Key: key, Name: strings.TrimSuffix(name, "-Base")})
		}
		out[i].Models = append(out[i].Models, m)
	}
	return out
}

func groupKey(g modelGroup) string { return g.Key }

func (g modelGroup) label() string {
	if len(g.Models) == 1 || g.Name == "" {
		return g.Models[0].Name
	}
	return g.Name
}

// versionName is what tells a model from the others of its group: its name without the
// original's, which stands above them. A name that does not start with that stays whole.
func versionName(group, name string) string {
	if group == "" || len(name) <= len(group) || !strings.EqualFold(name[:len(group)], group) {
		return name
	}
	rest := name[len(group):]
	if !strings.ContainsRune(" -_·(", []rune(rest)[0]) { // "M-3" is no part of "M-35B"
		return name
	}
	rest = strings.TrimLeft(rest, " -_·")
	if inner, ok := strings.CutPrefix(rest, "("); ok && strings.Index(inner, ")") == len(inner)-1 {
		rest = inner[:len(inner)-1]
	}
	if rest == "" {
		return name
	}
	return rest
}

// tailnetURLFrom is the access address the runners publish, from the first runner that
// names a service host; "" when none does.
func tailnetURLFrom(runners []Runner) string {
	for _, r := range runners {
		if r.FQDN != "" {
			return "http://" + r.FQDN + ":443"
		}
	}
	return ""
}

// defaultTailscaleURL finds the Tailscale Service host the colab_kernel runners publish:
// the SERVICE_FQDN the scripts name, else any *.ts.net host in them.
func defaultTailscaleURL(p Paths) string {
	path := p.runnersFile()
	if path == "" {
		return ""
	}
	runners, _ := readRunners(path)
	return tailnetURLFrom(runners)
}

// makeList has the bridge make the model list on a first start, and again after an update of the
// models an install carries.
func (a *App) makeList() {
	a.apply(func() { a.listMaking, a.listErr = true, "" })
	m, err := a.bridge.RunJSON(pushTimeout, "model_init")
	a.apply(func() {
		a.listMaking = false
		if ok, _ := m["ok"].(bool); err != nil || !ok {
			a.listErr = str(m, "error", "没能生成模型清单。")
			if err != nil {
				a.listErr = "没能生成模型清单：" + shortErr(err)
			}
			a.logf("%s", a.listErr)
		}
		a.reloadCatalog()
		if a.catalogSig.path == "" && a.listErr == "" {
			switch str(m, "state", "") {
			case "absent":
				a.listErr = "安装里缺少模型工具。请重新解压完整安装包，再点重试。"
			case "own":
				a.listErr = "请在自己的 colab-gpu-llm-service 目录运行 python scripts/colab_kernel.py --runners-only，清单会自动出现。"
			}
		}
	})
}

type catalogRead struct {
	sig              runnersSig
	models           []Model
	ts, sha, problem string
}

// Never hash a second read. An export may replace the file between the two.
func loadCatalog(p Paths, last runnersSig) *catalogRead {
	for _, path := range p.Runners {
		fi, err := os.Stat(path)
		if os.IsNotExist(err) || err == nil && fi.IsDir() {
			continue
		}
		if err != nil {
			return &catalogRead{problem: "无法读取模型清单，请检查文件权限。"}
		}
		sig := runnersSig{path, fi.Size(), fi.ModTime().UnixNano()}
		if sig == last {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return &catalogRead{problem: "无法读取模型清单，请检查文件权限。"}
		}
		runners, err := parseRunners(data)
		if err != nil {
			return &catalogRead{sig: sig, problem: "模型清单不完整，已暂停同步和加载。重新导出后会自动恢复。"}
		}
		sum := sha256.Sum256(data)
		return &catalogRead{sig: sig, models: catalogFrom(runners), ts: tailnetURLFrom(runners), sha: hex.EncodeToString(sum[:8])}
	}
	if last.path != "" {
		return &catalogRead{}
	}
	return nil
}

type runnersSig struct {
	path    string
	size    int64
	modNano int64
}

// ─── Lookups on the App's current catalog ────────────────────────────────────

func (a *App) modelByID(id string) *Model {
	for i := range a.catalog {
		if a.catalog[i].ID == id && id != "" {
			return &a.catalog[i]
		}
	}
	return nil
}

func (a *App) modelByAlias(alias string) *Model {
	for i := range a.catalog {
		if a.catalog[i].Alias == alias && alias != "" {
			return &a.catalog[i]
		}
	}
	return nil
}

func (a *App) modelName(id string) string {
	if m := a.modelByID(id); m != nil {
		return m.Name
	}
	return id
}

// reloadCatalog refreshes the list from the runners file if it changed. An access address
// found there fills an empty one (never replaces what the user typed).
func (a *App) reloadCatalog() {
	a.acceptCatalog(loadCatalog(a.paths, a.catalogSig))
}

// The tray skips access probes. Check the file independently, off the UI thread,
// also when an agent asks for the list immediately after exporting it.
func (a *App) refreshCatalog() {
	var last runnersSig
	a.onMain(func() { last = a.catalogSig })
	if read := loadCatalog(a.paths, last); read != nil {
		a.applyIf(func() bool { return last == a.catalogSig && a.acceptCatalog(read) })
	}
}

func (a *App) acceptCatalog(read *catalogRead) bool {
	if read == nil {
		return false
	}
	a.catalogSig = read.sig
	if read.problem != "" {
		if a.catalogErr == read.problem {
			return false
		}
		a.catalogErr = read.problem
		a.logf("%s", read.problem)
		return true
	}
	a.catalogErr = ""
	if read.sig.path != "" {
		a.listErr = ""
	}
	a.listChanged = a.catalogSHA != "" || a.connected
	a.catalog, a.catalogSHA, a.rail = read.models, read.sha, nil
	if a.tsURL.Peek() == "" && read.ts != "" {
		a.tsURL.Set(read.ts)
	}
	a.syncList()
	return true
}
