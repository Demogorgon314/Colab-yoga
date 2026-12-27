package main

import (
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// fixtureRunner is one entry of a runners file: slug, the alias llama-server reports,
// the shard sizes, and the boot script (with a fake key, to prove it is never surfaced).
type fixtureRunner struct {
	ID, Alias string
	Sizes     []int64
	FQDN      string
}

const fakeSecret = "test-only-runner-secret"

var shippedRunners = []fixtureRunner{
	{"qwen38-huihui-v2", "Huihui-Qwen3.8-Flash-Next-abliterated-v2-UD-Q4_K_XL", []int64{100_000_000_000, 15_000_000_000}, "qwen.fixture.ts.net"},
	{"gemma4-31b", "Gemma-4-31B-it-ARA-Heretic-Q8_0", []int64{34_800_000_000}, "qwen.fixture.ts.net"},
	{"qwen38-27b-rvn", "Qwen3.8-27B-RVN-Heretic-BF16", []int64{56_100_000_000}, "qwen.fixture.ts.net"},
	{"glm53-flash", "GLM-5.3-Flash-Uncensored-GSQ-RCO-Q4", []int64{138_200_000_000}, "qwen.fixture.ts.net"},
}

// fixtureDisplay is the display name, tags and note some fixture entries carry, the way an
// exporter may write them.
var fixtureDisplay = map[string]string{
	"qwen38-huihui-v2": `"name":"Qwen3.8-Flash-Next (Huihui v2)","tags":["125B-A6B MoE","UD-Q4_K_XL","视觉","MTP"],"note":"默认主力 · 104 tok/s",`,
	"gemma4-31b":       `"name":"Gemma-4-31B (ARA Heretic Q8_0)","tags":["31B 稠密","Q8_0","视觉","MTP"],"note":"约 1/3 显存，加载最快",`,
	"qwen38-27b-rvn":   `"name":"Qwen3.8-27B (RVN Heretic BF16)","tags":["27B 稠密","BF16","视觉","MTP"],"note":"原精度双重 ARA 破限",`,
	"glm53-flash":      `"name":"GLM-5.3-Flash (320B-A18B)","tags":["320B-A18B MoE","GSQ-RCO-Q4","视觉","部分专家放内存"],"note":"最大的一个",`,
	"m-q8-0":           `"name":"M (Q8_0)","tags":["Q8_0"],"added":true,`, // added from a link
	"qwen4-35b-a3b":    `"name":"Qwen4-35B-A3B (UD-Q8_K_XL)","tags":["35B-A3B MoE","UD-Q8_K_XL"],"base":"Qwen/Qwen4-35B-A3B",`,
	"qwen4-unbound":    `"name":"Qwen4-35B-A3B Unbound v1.4 (Q8_0)","tags":["35B-A3B MoE","Q8_0"],"base":"qwen/qwen4-35b-a3b","added":true,`,
}

// writeRunners writes a runners file with the entries in this order and returns its path.
func writeRunners(t *testing.T, dir string, runners []fixtureRunner) string {
	t.Helper()
	var parts []string
	for _, r := range runners {
		var files []string
		for i, sz := range r.Sizes {
			files = append(files, fmt.Sprintf(`{"name":"f%d.gguf","size":%d,"role":"main"}`, i, sz))
		}
		code := fmt.Sprintf("API_KEY = '%s'\\nprint('boot')", fakeSecret)
		if r.FQDN != "" {
			code = fmt.Sprintf("SERVICE_FQDN = \\\"%s\\\"\\n", r.FQDN) + code
		}
		parts = append(parts, fmt.Sprintf(`%q:{"slug":%q,"alias":%q,"title":"t",%s"root_dir":"/x","min_vram_mib":1,"files":[%s],"code":"%s"}`,
			r.ID, r.ID, r.Alias, fixtureDisplay[r.ID], strings.Join(files, ","), code))
	}
	path := filepath.Join(dir, "colab_kernel_runners.json")
	if err := os.WriteFile(path, []byte("{"+strings.Join(parts, ",")+"}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCatalogFollowsTheRunnersFileInOrderWithItsNames(t *testing.T) {
	path := writeRunners(t, t.TempDir(), shippedRunners)
	runners, err := readRunners(path)
	if err != nil {
		t.Fatal(err)
	}
	cat := catalogFrom(runners)
	if len(cat) != 4 || cat[0].ID != "qwen38-huihui-v2" || cat[3].ID != "glm53-flash" {
		t.Fatalf("catalog order/size: %+v", cat)
	}
	m := cat[0]
	if m.Name != "Qwen3.8-Flash-Next (Huihui v2)" || m.Alias != shippedRunners[0].Alias || len(m.Tags) == 0 || m.Note == "" {
		t.Errorf("a model shows the name, tags and note of its entry, with the file's alias: %+v", m)
	}
	if m.SizeGB < 114.99 || m.SizeGB > 115.01 {
		t.Errorf("size is the sum of the files: %v", m.SizeGB)
	}
}

func TestAModelTheUserAddedIsListedByAliasWithItsSummedSize(t *testing.T) {
	mine := fixtureRunner{"my-70b", "My-70B-Instruct-Q5_K_M", []int64{20_000_000_000, 21_500_000_000}, ""}
	runners, err := readRunners(writeRunners(t, t.TempDir(), append(append([]fixtureRunner{}, shippedRunners[:1]...), mine)))
	if err != nil {
		t.Fatal(err)
	}
	cat := catalogFrom(runners)
	if len(cat) != 2 || cat[1].ID != "my-70b" || cat[1].Name != "My-70B-Instruct-Q5_K_M" || cat[1].Alias != cat[1].Name ||
		len(cat[1].Tags) != 0 || cat[1].SizeGB < 41.4 || cat[1].SizeGB > 41.6 {
		t.Errorf("unknown model: %+v", cat)
	}
}

// family is a list in which two versions of one original stand apart.
func family() []fixtureRunner {
	return []fixtureRunner{{"qwen4-35b-a3b", "Qwen4-35B-A3B-UD-Q8_K_XL", []int64{63_200_000_000}, ""}, shippedRunners[1],
		shippedRunners[3], {"qwen4-unbound", "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", []int64{60_900_000_000}, ""}}
}

func TestVersionsOfOneOriginalStandTogether(t *testing.T) {
	runners, err := readRunners(writeRunners(t, t.TempDir(), family()))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range catalogFrom(runners) {
		ids = append(ids, m.ID)
	}
	if got := strings.Join(ids, " "); got != "qwen4-35b-a3b qwen4-unbound gemma4-31b glm53-flash" {
		t.Errorf("the lists follow the groups: %s", got)
	}
	groups := groupModels(catalogFrom(runners))
	if len(groups) != 3 || groups[0].Name != "Qwen4-35B-A3B" || len(groups[0].Models) != 2 || len(groups[1].Models) != 1 {
		t.Errorf("one original, however its name is written; no original, no group: %+v", groups)
	}
	if g := groupModels([]Model{{ID: "a", Base: "Qwen/Qwen3-8B-Base"}}); g[0].Name != "Qwen3-8B" {
		t.Errorf("the pretrained release goes by the model's name: %q", g[0].Name)
	}
}

func TestAVersionIsNamedByWhatTellsItApart(t *testing.T) {
	for _, c := range [][3]string{
		{"Qwen4-35B-A3B", "Qwen4-35B-A3B (UD-Q8_K_XL)", "UD-Q8_K_XL"},
		{"Qwen4-35B-A3B", "Qwen4-35B-A3B Unbound v1.4 (Q8_0)", "Unbound v1.4 (Q8_0)"},
		{"gemma-4-31B", "Gemma-4-31B-it (Q8_0)", "it (Q8_0)"},
		{"M", "M (a) (b)", "(a) (b)"},
		{"Qwen4-35B", "Qwen4-35Bx (Q8_0)", "Qwen4-35Bx (Q8_0)"},
		{"Qwen4-35B", "Huihui-Qwen4-35B (Q8_0)", "Huihui-Qwen4-35B (Q8_0)"},
		{"Qwen4-35B", "Qwen4-35B", "Qwen4-35B"}, {"Qwen4-35B", "Qwen4-35B ", "Qwen4-35B "}, {"", "M", "M"},
	} {
		if got := versionName(c[0], c[1]); got != c[2] {
			t.Errorf("%q of %q is %q, want %q", c[1], c[0], got, c[2])
		}
	}
}

func TestTheRailShowsAGroupAsOneCard(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1100, 760)
	for _, want := range []string{"Qwen4-35B-A3B", "2 个版本", "UD-Q8_K_XL", "Unbound v1.4 (Q8_0)"} {
		if !tt.HasText(want) {
			t.Errorf("%q is not shown: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("切换到 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("确认切换"); err != nil || a.switching != "qwen4-unbound" {
		t.Errorf("each version loads from its own row: %v, %q", err, a.switching)
	}
}

func TestGroupCardFoldsAndRemembers(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1100, 760)
	tt.Advance(2 * time.Second)

	belowBefore, ok := tt.Find("Gemma-4-31B (ARA Heretic Q8_0)")
	if !ok {
		t.Fatalf("card below group not found; texts %q", tt.Texts())
	}

	// Fold the group: its version rows disappear, the card below glides up, and the fold persists.
	if err := tt.Click("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(40 * time.Millisecond)
	mid, midOK := tt.Find("Gemma-4-31B (ARA Heretic Q8_0)")
	tt.Advance(2 * time.Second)
	if tt.moving() {
		t.Error("folding a group must come to rest")
	}
	for _, want := range []string{"Qwen4-35B-A3B", "2 个版本"} {
		if !tt.HasText(want) {
			t.Errorf("folded group header lacks %q: %q", want, tt.Texts())
		}
	}
	for _, hidden := range []string{"UD-Q8_K_XL", "Unbound v1.4 (Q8_0)"} {
		if tt.HasText(hidden) {
			t.Errorf("folded group still shows %q: %q", hidden, tt.Texts())
		}
	}
	belowAfter, ok := tt.Find("Gemma-4-31B (ARA Heretic Q8_0)")
	if !ok || belowAfter.Y >= belowBefore.Y-60 {
		t.Errorf("folding should reclaim the rows' height: before=%.1f after=%.1f (found %v)", belowBefore.Y, belowAfter.Y, ok)
	}
	if !midOK || mid.Y >= belowBefore.Y-5 || mid.Y <= belowAfter.Y+5 {
		t.Errorf("folding should glide between open and closed: before=%.1f mid=%.1f after=%.1f", belowBefore.Y, mid.Y, belowAfter.Y)
	}
	if got := strSlice(a.set.Load(), "collapsedGroups"); len(got) != 1 || got[0] != "qwen/qwen4-35b-a3b" {
		t.Errorf("folded group not persisted in settings.json: %v", got)
	}

	// A new console reads the persisted fold and opens with the group already folded.
	restarted := newApp(a.paths)
	if !restarted.groupFolded("qwen/qwen4-35b-a3b") {
		t.Error("a restarted console must remember folded groups")
	}

	// While folded, a version that runs still shows a one-line status under the header.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || tt.HasText("UD-Q8_K_XL") {
		t.Errorf("folded group with a running version should show only that version: %q", tt.Texts())
	}

	// Switching to another version in the folded group surfaces the loading version instead.
	a.switching = "qwen4-35b-a3b"
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("UD-Q8_K_XL") || !tt.HasText("加载中") || tt.HasText("Unbound v1.4 (Q8_0)") {
		t.Errorf("folded group with a loading version should show it: %q", tt.Texts())
	}
	a.switching = ""
	a.status.LLM.Alias, a.status.LLM.ModelID = "Gemma-4-31B-it-ARA-Heretic-Q8_0", "gemma4-31b"
	tt.Frame()
	tt.Advance(2 * time.Second)

	// Expand again: rows return and settings.json clears the fold.
	if err := tt.Click("展开 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if tt.moving() {
		t.Error("expanding a group must come to rest")
	}
	for _, want := range []string{"UD-Q8_K_XL", "Unbound v1.4 (Q8_0)"} {
		if !tt.HasText(want) {
			t.Errorf("expanded group lacks %q: %q", want, tt.Texts())
		}
	}
	if got := strSlice(a.set.Load(), "collapsedGroups"); len(got) != 0 {
		t.Errorf("expanding should clear collapsedGroups: %v", got)
	}

	// Under reduce motion, folding settles immediately.
	tt.SetReduceMotion(true)
	if err := tt.Click("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.moving() || tt.HasText("UD-Q8_K_XL") {
		t.Errorf("reduce motion fold: moving=%v texts=%q", tt.moving(), tt.Texts())
	}

	// If a folded group drops to one version, that sole model is shown normally, not hidden.
	writeRunners(t, a.paths.ConfigDir, []fixtureRunner{family()[0], shippedRunners[1]})
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(a.paths.ConfigDir, "colab_kernel_runners.json"), later, later)
	a.reloadCatalog()
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("Qwen4-35B-A3B (UD-Q8_K_XL)") {
		t.Errorf("a group narrowed to one version must not stay hidden: %q", tt.Texts())
	}
}

func TestHideSeriesInRailAndRestore(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1200, 800)
	tt.Advance(2 * time.Second)

	// Right-clicking a multi-version group header hides the whole series at once with an Undo.
	if err := tt.RightClick("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在侧栏隐藏这个系列"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Advance(2 * time.Second)
	if tt.moving() {
		t.Error("hiding a series must come to rest")
	}
	if tt.HasText("UD-Q8_K_XL") || tt.HasText("Unbound v1.4 (Q8_0)") {
		t.Errorf("hidden series versions must leave the rail: %q", tt.Texts())
	}
	if !tt.HasText("已隐藏 1 个系列") {
		t.Errorf("hidden tray must appear: %q", tt.Texts())
	}

	// Undo toast brings the just-hidden series right back.
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("UD-Q8_K_XL") || tt.HasText("已隐藏") {
		t.Errorf("undo toast should restore the hidden series: %q", tt.Texts())
	}

	// Hide both the multi-version series and a base-less solo model (leading-space key), and verify persistence.
	if err := tt.RightClick("收起 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在侧栏隐藏这个系列"); err != nil {
		t.Fatal(err)
	}
	if err := tt.RightClick("GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在侧栏隐藏"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("已隐藏 2 个系列") || tt.HasExactText("GLM-5.3-Flash (320B-A18B)") {
		t.Errorf("both hidden series should move to tray: %q", tt.Texts())
	}
	restarted := newApp(a.paths)
	if !restarted.groupHidden("qwen/qwen4-35b-a3b") || !restarted.groupHidden(" glm53-flash") {
		t.Errorf("restarted console must keep both base-keyed and solo hidden groups: %+v", restarted.hidden)
	}

	// A running model cannot be hidden from the rail.
	if a.cannotHide(modelGroup{Key: " gemma4-31b", Models: []Model{*a.modelByID("gemma4-31b")}}) == "" {
		t.Error("a running model must not be hideable")
	}

	// If a version inside a hidden series starts running, the series surfaces in the rail automatically.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || !tt.HasText("已隐藏 1 个系列") {
		t.Errorf("a hidden series whose version runs must surface in the rail: %q", tt.Texts())
	}
	// Switching back returns it cleanly to the hidden tray.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Gemma-4-31B-it-ARA-Heretic-Q8_0", "gemma4-31b"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasText("已隐藏 2 个系列") {
		t.Errorf("switching away should leave the hidden preference intact: %q", tt.Texts())
	}

	// Expanding the tray lets the user bring hidden series back in one click.
	if err := tt.Click("查看已隐藏的模型"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if err := tt.Click("显示 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("UD-Q8_K_XL") || !tt.HasText("已隐藏 1 个系列") {
		t.Errorf("restoring one series should bring it back: %q", tt.Texts())
	}
	if err := tt.Click("显示 GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if tt.HasText("已隐藏") || a.hiddenOpen || tt.moving() {
		t.Errorf("restoring the last hidden series must close and hide the tray cleanly: open=%v moving=%v texts=%q",
			a.hiddenOpen, tt.moving(), tt.Texts())
	}
	if got := readGroupSet(a.set.Load(), "hiddenGroups"); len(got) != 0 {
		t.Errorf("restoring all series should clear hiddenGroups: %+v", got)
	}
}

func TestHideSingleVersionInGroupAndRestore(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1200, 800)
	tt.Advance(2 * time.Second)

	// Right-clicking one version inside a multi-version group hides only that version.
	if err := tt.RightClick("Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("隐藏这个版本"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Advance(2 * time.Second)
	if tt.HasExactText("Unbound v1.4 (Q8_0)") {
		t.Errorf("individually hidden version must leave the rail: %q", tt.Texts())
	}
	if !tt.HasText("Qwen4-35B-A3B (UD-Q8_K_XL)") || !tt.HasText("已隐藏 1 个版本") {
		t.Errorf("sibling should remain visible and tray should count the version: %q", tt.Texts())
	}

	// Undo restores the version cleanly.
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || tt.HasText("已隐藏") {
		t.Errorf("undo should restore the version: %q", tt.Texts())
	}

	// Hide again and verify persistence across restart + auto-surface while running.
	if err := tt.RightClick("Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("隐藏这个版本"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	restarted := newApp(a.paths)
	if !restarted.modelHidden("qwen4-unbound") {
		t.Errorf("restarted console must keep hiddenModels: %+v", restarted.hiddenModels)
	}
	a.status.LLM.Alias, a.status.LLM.ModelID = "Qwen4-35B-A3B-Unbound-v1.4-Q8_0", "qwen4-unbound"
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasExactText("Unbound v1.4 (Q8_0)") || tt.HasExactText("已隐藏 1 个版本") {
		t.Errorf("hidden version that starts running must surface in the rail: %q", tt.Texts())
	}
	a.status.LLM.Alias, a.status.LLM.ModelID = "Gemma-4-31B-it-ARA-Heretic-Q8_0", "gemma4-31b"
	tt.Frame()
	tt.Advance(2 * time.Second)

	// Restore from the bottom hidden tray in one click.
	if err := tt.Click("查看已隐藏的模型"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if err := tt.Click("显示 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("Unbound v1.4 (Q8_0)") || tt.HasText("已隐藏") {
		t.Errorf("restoring the last hidden version must clear the tray: %q", tt.Texts())
	}
}

func TestPinAndReorderSeriesAndVersions(t *testing.T) {
	a := fakeApp(t)
	writeRunners(t, a.paths.ConfigDir, family())
	a.reloadCatalog()
	tt := show(t, a, 1200, 800)
	tt.Advance(2 * time.Second)

	// Star-pinning a solo card elevates it immediately and glides it monotonically to the top.
	glmBefore, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	if err := tt.Click("置顶 GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	if a.flyingGroup != " glm53-flash" || a.flyPhase != 1 {
		t.Errorf("pinning a card should elevate it during flight: flyingGroup=%q phase=%d", a.flyingGroup, a.flyPhase)
	}
	tt.Advance(60 * time.Millisecond)
	glm60, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	tt.Advance(70 * time.Millisecond)
	glm130, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	tt.Advance(90 * time.Millisecond)
	glm220, _ := tt.Find("GLM-5.3-Flash (320B-A18B)")
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	vis := a.visibleGroups()
	if len(vis) < 2 || vis[0].Key != " glm53-flash" {
		t.Fatalf("pinned solo card must be first: %+v", vis)
	}
	glmBox, ok1 := tt.Find("GLM-5.3-Flash (320B-A18B)")
	qwenBox, ok2 := tt.Find("Qwen4-35B-A3B")
	if !ok1 || !ok2 || glmBox.Y >= qwenBox.Y {
		t.Errorf("pinned card should render above unpinned: glm=%.1f qwen=%.1f", glmBox.Y, qwenBox.Y)
	}
	if !(glmBefore.Y > glm60.Y && glm60.Y > glm130.Y && glm130.Y > glm220.Y && glm220.Y >= glmBox.Y-2) {
		t.Errorf("pinned card should glide monotonically along critically-damped curve: before=%.1f t60=%.1f t130=%.1f t220=%.1f after=%.1f",
			glmBefore.Y, glm60.Y, glm130.Y, glm220.Y, glmBox.Y)
	}

	// Star-pinning a version inside a multi-version group elevates it without shifting the group box.
	qwenHeaderBefore, _ := tt.Find("收起 Qwen4-35B-A3B")
	uBefore, _ := tt.Find("Unbound v1.4 (Q8_0)")
	if err := tt.Click("置顶 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if a.flyingModel != "qwen4-unbound" || a.flyPhase != 1 {
		t.Errorf("pinning a version should elevate it during flight: flyingModel=%q phase=%d", a.flyingModel, a.flyPhase)
	}
	tt.Advance(60 * time.Millisecond)
	u60, _ := tt.Find("Unbound v1.4 (Q8_0)")
	qwenHeader60, _ := tt.Find("收起 Qwen4-35B-A3B")
	tt.Advance(70 * time.Millisecond)
	u130, _ := tt.Find("Unbound v1.4 (Q8_0)")
	qwenHeader130, _ := tt.Find("收起 Qwen4-35B-A3B")
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	qg := a.visibleGroup("qwen/qwen4-35b-a3b")
	if len(qg.Models) != 2 || qg.Models[0].ID != "qwen4-unbound" {
		t.Fatalf("pinned version must be first in its group: %+v", qg.Models)
	}
	uBox, okU := tt.Find("Unbound v1.4 (Q8_0)")
	qBox, okQ := tt.Find("UD-Q8_K_XL")
	if !okU || !okQ || uBox.Y >= qBox.Y {
		t.Errorf("pinned version should render above sibling: unbound=%.1f ud=%.1f", uBox.Y, qBox.Y)
	}
	if qwenHeader60.Y != qwenHeaderBefore.Y || qwenHeader130.Y != qwenHeaderBefore.Y {
		t.Errorf("pinning a version must not shift the outer series box: before=%.1f t60=%.1f t130=%.1f",
			qwenHeaderBefore.Y, qwenHeader60.Y, qwenHeader130.Y)
	}
	if !(uBefore.Y > u60.Y && u60.Y > u130.Y && u130.Y >= uBox.Y-2) {
		t.Errorf("pinned version should glide monotonically without bounce: before=%.1f t60=%.1f t130=%.1f after=%.1f",
			uBefore.Y, u60.Y, u130.Y, uBox.Y)
	}

	// Unpin both and reorder via context menu + drag helper; verify persistence across restart.
	if err := tt.Click("取消置顶 GLM-5.3-Flash (320B-A18B)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("取消置顶 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)

	// Pinning an item already at the top skips flight elevation while still pinning it.
	if err := tt.Click("置顶 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	if a.flyPhase != 0 || !a.groupPinned("qwen/qwen4-35b-a3b") {
		t.Errorf("pinning already-first card should not elevate: phase=%d pinned=%v", a.flyPhase, a.groupPinned("qwen/qwen4-35b-a3b"))
	}
	if err := tt.Click("取消置顶 Qwen4-35B-A3B"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)

	if err := tt.RightClick("Unbound v1.4 (Q8_0)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("上移"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	if got := a.visibleGroup("qwen/qwen4-35b-a3b").Models[0].ID; got != "qwen4-unbound" {
		t.Errorf("moving version up should put it first: %q", got)
	}

	a.reorderGroup(" glm53-flash", "qwen/qwen4-35b-a3b")
	a.settleFlight()
	tt.Frame()
	tt.Advance(2 * time.Second)
	if got := a.visibleGroups()[0].Key; got != " glm53-flash" {
		t.Errorf("drag reorderGroup should move target to top: %q", got)
	}

	restarted := newApp(a.paths)
	if restarted.visibleGroups()[0].Key != " glm53-flash" ||
		restarted.visibleGroup("qwen/qwen4-35b-a3b").Models[0].ID != "qwen4-unbound" {
		t.Errorf("restarted console must preserve custom groupOrder and modelOrder: groups=%+v qwen=%+v",
			restarted.visibleGroups(), restarted.visibleGroup("qwen/qwen4-35b-a3b").Models)
	}
}

// TestPinFlightSnapshots writes mid-flight and settled rail PNGs when SNAP_DIR is set.
func TestPinFlightSnapshots(t *testing.T) {
	dir := os.Getenv("SNAP_DIR")
	if dir == "" {
		t.Skip("set SNAP_DIR to write pin flight screenshots")
	}
	save := func(tt *window, name string) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	for _, theme := range []string{"dark", "light"} {
		a := fakeApp(t)
		a.themeName = theme
		writeRunners(t, a.paths.ConfigDir, family())
		a.reloadCatalog()
		tt := show(t, a, 1200, 800)
		tt.Advance(2 * time.Second)

		if err := tt.Click("置顶 Qwen4-35B-A3B Unbound v1.4 (Q8_0)"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(110 * time.Millisecond)
		save(tt, "pin_version_midflight_"+theme)
		a.settleFlight()
		tt.Frame()
		tt.Advance(2 * time.Second)

		if err := tt.Click("置顶 GLM-5.3-Flash (320B-A18B)"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(110 * time.Millisecond)
		save(tt, "pin_card_midflight_"+theme)
		a.settleFlight()
		tt.Frame()
		tt.Advance(2 * time.Second)
		save(tt, "pin_settled_"+theme)
	}
}

func TestTheScriptsKeysAreNeverKept(t *testing.T) {
	runners, err := readRunners(writeRunners(t, t.TempDir(), shippedRunners))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%+v %+v", runners, catalogFrom(runners)); strings.Contains(got, fakeSecret) {
		t.Errorf("a runner script leaked into the parsed data: %s", got)
	}
}

func TestOddRunnersFiles(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"array": `[1,2]`, "empty": ``, "junk": `{"a":`} {
		p := filepath.Join(dir, name+".json")
		_ = os.WriteFile(p, []byte(body), 0o644)
		if rs, _ := readRunners(p); len(catalogFrom(rs)) != 0 {
			t.Errorf("%s: %+v", name, rs)
		}
	}
	p := filepath.Join(dir, "mixed.json")
	_ = os.WriteFile(p, []byte(`{"bad":7,"good":{"alias":"A","files":[{"size":2e9}]},"":{"alias":"nameless"}}`), 0o644)
	rs, err := readRunners(p)
	if err != nil || len(rs) != 1 || rs[0].ID != "good" || rs[0].Alias != "A" || rs[0].SizeBytes != 2e9 {
		t.Errorf("entries that are not runners are skipped, the key is the id when there is no slug: %+v %v", rs, err)
	}
}

func TestTailnetHostFromTheRunners(t *testing.T) {
	dir := t.TempDir()
	p := Paths{Runners: []string{writeRunners(t, dir, shippedRunners)}}
	if got := defaultTailscaleURL(p); got != "http://qwen.fixture.ts.net:443" {
		t.Errorf("SERVICE_FQDN: %q", got)
	}
	// No SERVICE_FQDN line: any *.ts.net host in the scripts will do, not only *.tailNNN.ts.net.
	only := filepath.Join(dir, "other.json")
	_ = os.WriteFile(only, []byte(`{"m":{"alias":"A","code":"url = 'http://llm.mytailnet.example-corp.ts.net:8081/v1'"}}`), 0o644)
	if got := defaultTailscaleURL(Paths{Runners: []string{only}}); got != "http://llm.mytailnet.example-corp.ts.net:443" {
		t.Errorf("any ts.net host: %q", got)
	}
	// SERVICE_FQDN beats another ts.net host mentioned earlier in the script.
	both := filepath.Join(dir, "both.json")
	_ = os.WriteFile(both, []byte(`{"m":{"alias":"A","code":"# see node.tailabc.ts.net\nSERVICE_FQDN = 'svc.tailabc.ts.net'"}}`), 0o644)
	if got := defaultTailscaleURL(Paths{Runners: []string{both}}); got != "http://svc.tailabc.ts.net:443" {
		t.Errorf("SERVICE_FQDN wins: %q", got)
	}
	none := filepath.Join(dir, "none.json")
	_ = os.WriteFile(none, []byte(`{"m":{"alias":"A","code":"print(1)"}}`), 0o644)
	if got := defaultTailscaleURL(Paths{Runners: []string{none}}); got != "" {
		t.Errorf("nothing to recognise: %q", got)
	}
	if got := defaultTailscaleURL(Paths{}); got != "" {
		t.Errorf("no runners file: %q", got)
	}
}

func TestAccessAddressFromRunnersFillsOnlyAnEmptyOne(t *testing.T) {
	a := fakeApp(t)
	if a.tsURL.Peek() != "http://qwen.example.ts.net:443" { // fakeApp sets its own after newApp
		t.Fatalf("setup: %q", a.tsURL.Peek())
	}
	b := newApp(a.paths)
	if b.tsURL.Peek() != "http://qwen.fixture.ts.net:443" {
		t.Errorf("a new console takes the host the runners name: %q", b.tsURL.Peek())
	}
	_ = b.set.Set(map[string]any{"accessTailscaleURL": "http://typed.by.user.ts.net:443"})
	c := newApp(a.paths)
	if c.tsURL.Peek() != "http://typed.by.user.ts.net:443" {
		t.Errorf("what the user typed wins: %q", c.tsURL.Peek())
	}
}

func TestCatalogReloadsWhenTheFileChangesAndEmptiesWhenItGoes(t *testing.T) {
	a := fakeApp(t)
	if len(a.catalog) != 4 {
		t.Fatalf("start: %d models", len(a.catalog))
	}
	path := a.paths.Runners[0]
	writeRunners(t, filepath.Dir(path), append(append([]fixtureRunner{}, shippedRunners...),
		fixtureRunner{"my-70b", "My-70B", []int64{1_000_000_000}, ""}))
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(path, later, later)
	a.reloadCatalog()
	if len(a.catalog) != 5 || a.modelByAlias("My-70B") == nil {
		t.Errorf("the new model should show: %+v", a.catalog)
	}
	_ = os.Remove(path)
	a.reloadCatalog()
	if len(a.catalog) != 0 {
		t.Errorf("no runners file, no models: %+v", a.catalog)
	}
}

func TestServedModelTrustsTheAliasOverAnIdTheServerGuessed(t *testing.T) {
	a := fakeApp(t)
	// An older server reported the first known model for an alias it did not know.
	a.status.LLM.Alias, a.status.LLM.ModelID = "Totally-Other-Model", "qwen38-huihui-v2"
	id, alias, online := a.servedModel()
	if id != "" || alias != "Totally-Other-Model" || !online {
		t.Errorf("unknown alias must not become a known model: %q %q %v", id, alias, online)
	}
	// A model the user added is found by its alias even if the server sent no id.
	a.catalog = append(a.catalog, Model{ID: "my-70b", Name: "My-70B", Alias: "My-70B-Q5"})
	a.status.LLM.Alias, a.status.LLM.ModelID = "My-70B-Q5", ""
	if id, _, _ := a.servedModel(); id != "my-70b" {
		t.Errorf("alias lookup: %q", id)
	}
	// With no runners file here, the server's own id is all there is, and it stands.
	a.catalog = nil
	a.status.LLM.Alias, a.status.LLM.ModelID = "Whatever", "from-server"
	if id, _, _ := a.servedModel(); id != "from-server" {
		t.Errorf("server id without a catalog: %q", id)
	}
}

func TestUnknownModelRunningIsShownByAlias(t *testing.T) {
	a := fakeApp(t)
	a.status.LLM.Alias, a.status.LLM.ModelID = "Totally-Other-Model", ""
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "Totally-Other-Model") {
		t.Errorf("the running model's alias should be the headline; texts %q", tt.Texts())
	}
	running := 0
	for _, s := range tt.Texts() {
		if s == "运行中" {
			running++
		}
	}
	if running != 1 { // the pill in the "当前模型" card; a rail row marked running would add one
		t.Errorf("no rail row may be marked running for a model it does not list: %d pills", running)
	}
}

func TestCustomModelAppearsInRailAndSwitchMenu(t *testing.T) {
	a := fakeApp(t)
	a.catalog = append(a.catalog, Model{ID: "my-70b", Name: "My-70B-Instruct-Q5_K_M", Alias: "My-70B-Instruct-Q5_K_M", SizeGB: 41.5})
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "My-70B-Instruct-Q5_K_M") {
		t.Fatalf("the user's own model should be in the list; texts %q", tt.Texts())
	}
	if err := tt.Click("切换到 My-70B-Instruct-Q5_K_M"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "" || !hasTextPart(tt, "确认切换") {
		t.Fatalf("switch must ask first for the custom model: switching=%q texts %q", a.switching, tt.Texts())
	}
	if err := tt.Click("确认切换"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "my-70b" {
		t.Errorf("confirming must load the custom model: switching=%q", a.switching)
	}
}

func TestNoRunnersShowsTheExportHintAndNoModels(t *testing.T) {
	a := fakeApp(t)
	a.catalog, a.catalogSig = nil, runnersSig{}
	a.status.LLM.Online = false
	tt := show(t, a, 1440, 900)
	if !hasTextPart(tt, "还没有模型") || hasTextPart(tt, "colab_kernel.py") {
		t.Errorf("the empty list says so in a line and keeps the steps a click away; texts %q", tt.Texts())
	}
	if hasTextPart(tt, "Gemma-4-31B (ARA Heretic Q8_0)") {
		t.Error("no model names may be invented when there is no runners file")
	}
	if err := tt.Click("怎么导出"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	for _, want := range []string{exportCommand(runtime.GOOS), a.paths.ConfigDir, ".secrets.json"} {
		if !hasTextPart(tt, want) {
			t.Errorf("the steps lack %q; texts %q", want, tt.Texts())
		}
	}
	// The command is there to be read: it must not be cut short.
	full := ui.NewTester(func() {
		ui.Current().SetTheme(consoleTheme("dark"))
		ui.Row().Children(func() { words(exportCommand("darwin"), 12, pal.Text, s.Font(fontMono), s.NoWrap(true)) })
	}, 1200, 80)
	defer full.Close()
	need, _ := full.Find(exportCommand("darwin"))
	if r, ok := tt.Find(exportCommand(runtime.GOOS)); !ok || r.W < need.W-8 {
		t.Errorf("the command has %.0f of the %.0f DIPs it needs", r.W, need.W)
	}
	if err := tt.Click("打开项目页"); err != nil || len(a.opened) != 1 || a.opened[0] != llmServicePage {
		t.Errorf("the project page: %v, opened %q", err, a.opened)
	}
	if err := tt.Click("重新检查"); err != nil || len(a.catalog) == 0 {
		t.Errorf("a list that is there must be found at once: %v", err)
	}
	fresh := newApp(Paths{ConfigDir: t.TempDir(), Settings: filepath.Join(t.TempDir(), "s.json")})
	if len(fresh.catalog) != 0 || fresh.tsURL.Peek() != "" {
		t.Errorf("an install without runners starts empty: %+v %q", fresh.catalog, fresh.tsURL.Peek())
	}
}

// ─── control token ───────────────────────────────────────────────────────────

func TestPostCarriesTheBearerFromTheTokenFile(t *testing.T) {
	var gotAuth atomic.Value
	var gets atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		if r.Method == "GET" {
			gets.Add(1)
			if r.Header.Get("Authorization") != "Bearer def456" {
				t.Error("full status polls must carry the current control token")
			}
		}
		_, _ = w.Write([]byte(`{"server_version":"x"}`))
	}))
	defer hs.Close()
	tok := filepath.Join(t.TempDir(), "server_token.json")
	s := newServer(tok)

	if _, err := s.Post(hs.URL, "/api/touch", map[string]any{}); err != nil || gotAuth.Load() != "" {
		t.Fatalf("no token file yet (an older server): err %v header %q", err, gotAuth.Load())
	}
	_ = os.WriteFile(tok, []byte(`{"token":"abc123","saved":1}`), 0o644)
	if _, err := s.Post(hs.URL, "/api/touch", map[string]any{}); err != nil || gotAuth.Load() != "Bearer abc123" {
		t.Fatalf("err %v header %q", err, gotAuth.Load())
	}
	// A wake or discover rewrites the file while the console runs: the next call uses it.
	_ = os.WriteFile(tok, []byte(`{"token":"def456"}`), 0o644)
	_, _ = s.Post(hs.URL, "/api/config_idle", map[string]any{})
	if gotAuth.Load() != "Bearer def456" {
		t.Errorf("token not re-read: %q", gotAuth.Load())
	}
	if _, err := s.Status(hs.URL, ""); err != nil || gets.Load() != 1 {
		t.Errorf("status: %v", err)
	}
	for _, bad := range []string{`not json`, `{"token":7}`, `{}`} {
		_ = os.WriteFile(tok, []byte(bad), 0o644)
		if s.token() != "" {
			t.Errorf("%q should read as no token", bad)
		}
	}
	if newServer("").token() != "" {
		t.Error("no path, no token")
	}
}

func TestAnUnauthorizedAnswerIsDistinguishedAndTriggersARefresh(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer hs.Close()
	tok := filepath.Join(t.TempDir(), "server_token.json")
	_ = os.WriteFile(tok, []byte(`{"token":"stale"}`), 0o644)
	s := newServer(tok)
	_, err := s.Post(hs.URL, "/api/disconnect", nil)
	if err != errUnauthorized {
		t.Fatalf("401 must be errUnauthorized, got %v", err)
	}
	if !strings.Contains(shortErr(err), "令牌") {
		t.Errorf("the message should name the token: %q", shortErr(err))
	}
	a := fakeApp(t)
	a.noteAuth(err)
	if !a.tokenStale || !a.discovering {
		t.Errorf("a refused call must start fetching the current token: stale %v discovering %v", a.tokenStale, a.discovering)
	}
	a.discovering = false
	a.noteAuth(fmt.Errorf("HTTP 500"))
	if a.discovering {
		t.Error("only a 401 refreshes the token")
	}
	_ = os.WriteFile(tok, []byte(`{"token":"fresh"}`), 0o644)
	if _, err := s.Post(hs.URL, "/api/disconnect", nil); err != nil {
		t.Errorf("after the refresh the call goes through: %v", err)
	}
}

func TestBridgeTokenPathIsPerUserNotInTheRepo(t *testing.T) {
	local := t.TempDir()
	p := pathsFor(local, filepath.Join(local, "Programs", "Colab-yoga"))
	if p.Token != filepath.Join(local, "Colab-yoga", "server_token.json") {
		t.Errorf("token path: %q", p.Token)
	}
}

func TestVRAMFilteringInPickerAndRail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "colab_kernel_runners.json")
	raw := `{
		"big-96g":{"slug":"big-96g","alias":"Big-96G","name":"Big Model (G4)","min_vram_mib":85000,"files":[{"size":62000000000}],"code":""},
		"small-24g":{"slug":"small-24g","alias":"Small-24G","name":"Small Model (L4)","min_vram_mib":21500,"files":[{"size":32000000000}],"code":""}
	}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	runners, err := readRunners(path)
	if err != nil {
		t.Fatal(err)
	}
	cat := catalogFrom(runners)
	if len(cat) != 2 || cat[0].MinVRAMGB < 82 || cat[1].MinVRAMGB < 20 || cat[1].MinVRAMGB > 22 {
		t.Fatalf("unexpected MinVRAMGB: %+v", cat)
	}
	if reason := modelVRAMShortage(&cat[0], 22.5); reason == "" {
		t.Error("85000 MiB model must report shortage on 22.5 GB L4")
	}
	if reason := modelVRAMShortage(&cat[1], 22.5); reason != "" {
		t.Errorf("21500 MiB model must fit 22.5 GB L4, got %q", reason)
	}
	if reason := modelVRAMShortage(&cat[0], 95.6); reason != "" {
		t.Errorf("85000 MiB model must fit 95.6 GB G4, got %q", reason)
	}

	a := fakeApp(t)
	stateNoModel(a)
	a.catalog = cat
	a.status.GPUName = "NVIDIA L4"
	a.status.VRAMTotal = 22.5
	a.lastModel = "big-96g" // last model does not fit L4

	if got := a.defaultPick(); got != "small-24g" {
		t.Fatalf("defaultPick on L4 must skip G4-only lastModel: got %q", got)
	}

	tt := show(t, a, 1024, 640)
	tt.Advance(2 * time.Second)
	if err := tt.Click("加载模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !hasTextPart(tt, "显存不足") {
		t.Errorf("oversized model should be marked 显存不足; texts %q", tt.Texts())
	}
	// Choosing the oversized model disables confirmation.
	if err := tt.Click("选择 Big Model (G4)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("加载上次使用"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "" {
		t.Errorf("oversized model must not start loading: switching=%q", a.switching)
	}
	// Choosing the fitting L4 model loads cleanly.
	if err := tt.Click("选择 Small Model (L4)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("加载所选"); err != nil {
		t.Fatal(err)
	}
	if a.switching != "small-24g" {
		t.Errorf("fitting L4 model should start loading: switching=%q", a.switching)
	}
}

func TestRunnerAPIKeyCopyNeverExposesSecret(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "colab_kernel_runners.json")
	const secret = "sk-fixture-test-key-987654"
	raw := `{"m1":{"slug":"m1","alias":"M1-Alias","name":"M1","files":[{"size":1000000000}],"code":"SERVICE_FQDN = 'm1.example.ts.net'\nKEY = '` + secret + `'\n"}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	runners, err := readRunners(path)
	if err != nil || len(runners) != 1 || !runners[0].HasAPIKey {
		t.Fatalf("expected HasAPIKey=true, got err=%v runners=%+v", err, runners)
	}
	if got := readRunnerAPIKey(path, "m1"); got != secret {
		t.Fatalf("readRunnerAPIKey: got %q", got)
	}

	a := fakeApp(t)
	a.paths.Runners = []string{path}
	a.catalog = catalogFrom(runners)
	tt := show(t, a, 1440, 1200)
	tt.Advance(2 * time.Second)
	tt.Frame()
	if hasTextPart(tt, secret) {
		t.Fatal("API key must never appear in plaintext in the UI")
	}
	if !hasTextPart(tt, "复制 API Key") {
		t.Fatalf("access card must offer 复制 API Key; texts %q", tt.Texts())
	}
	a.copyAPIKey("m1")
	if a.clip != secret {
		t.Errorf("copyAPIKey did not copy secret to clipboard: %q", a.clip)
	}
	for _, l := range a.logs {
		if strings.Contains(l, secret) {
			t.Errorf("API key must never be logged: %q", l)
		}
	}
}

func TestCloudflareConfigNeverExposesSecretsAndProbesWithAuth(t *testing.T) {
	dir := t.TempDir()
	cfPath := filepath.Join(dir, "cloudflare_tunnel.json")
	tokSecret := "ey-cf-tunnel-secret-never-render"
	keySecret := "sk-colab-secret-never-render"

	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			sawAuth = r.Header.Get("Authorization")
			if sawAuth != "Bearer "+keySecret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"CF-Model","meta":{"n_ctx":131072}}]}`))
		case "/slots":
			if r.Header.Get("Authorization") != "Bearer "+keySecret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`[{"is_processing":false}]`))
		}
	}))
	defer srv.Close()

	a := fakeApp(t)
	a.paths.Cloudflare = cfPath
	a.accessMode = "cloudflare"
	a.cfURL.Set(srv.URL + "/v1/")
	a.cfTokenDraft.Set(tokSecret)
	a.cfAPIKeyDraft.Set(keySecret)
	a.cfDisableTailscale = true
	a.saveCloudflareSettings()

	if a.cfTokenDraft.Peek() != "" || a.cfAPIKeyDraft.Peek() != "" {
		t.Fatalf("drafts must be cleared right after save")
	}
	if !a.cfTokenSet || !a.cfAPIKeySet {
		t.Fatalf("expected cfTokenSet and cfAPIKeySet to be true")
	}
	if a.activeAccessURL() != srv.URL {
		t.Fatalf("normalized activeAccessURL = %q, want %q", a.activeAccessURL(), srv.URL)
	}
	// Secrets must NOT land in settings.json.
	if b, err := os.ReadFile(a.paths.Settings); err == nil {
		if strings.Contains(string(b), tokSecret) || strings.Contains(string(b), keySecret) {
			t.Fatalf("Cloudflare secrets must never be written to settings.json")
		}
	}

	probe := probeLlamaAuth(a.activeAccessURL(), a.activeProbeAPIKey())
	if !probe.OK || probe.Alias != "CF-Model" || probe.NCtx != 131072 {
		t.Fatalf("probeLlama with Bearer auth failed: %+v (auth=%q)", probe, sawAuth)
	}

	// Render both Connection and Dashboard pages: secrets must never appear in UI or logs.
	a.page = "connection"
	tt := show(t, a, 1440, 1200)
	tt.Advance(2 * time.Second)
	tt.Frame()
	if hasTextPart(tt, tokSecret) || hasTextPart(tt, keySecret) {
		t.Fatal("Cloudflare secrets must never appear in Connection UI")
	}
	a.page = "dashboard"
	tt.Frame()
	if hasTextPart(tt, tokSecret) || hasTextPart(tt, keySecret) {
		t.Fatal("Cloudflare secrets must never appear in Dashboard UI")
	}
	a.copyAPIKey("")
	if a.clip != keySecret {
		t.Fatalf("copyAPIKey in cloudflare mode copied %q, want keySecret", a.clip)
	}
	for _, l := range a.logs {
		if strings.Contains(l, tokSecret) || strings.Contains(l, keySecret) {
			t.Errorf("Cloudflare secret leaked into log: %q", l)
		}
	}
}

func TestLiveThroughputAndConcurrencyRenderOnDashboard(t *testing.T) {
	a := fakeApp(t)
	a.applyStatus(&Status{
		ServerVersion: "1.4.0",
		GPUName:       "RTX PRO 6000",
		VRAMUsed:      90,
		VRAMTotal:     96,
		RAMUsed:       40,
		RAMTotal:      176,
		DiskUsed:      80,
		DiskTotal:     200,
		LLM: &LLMServer{
			Online:        true,
			Alias:         "Qwen4-35B-A3B",
			ModelID:       "m1",
			SlotsTotal:    2,
			SlotsBusy:     2,
			NCtx:          1048576,
			DecodeTPS:     248.6,
			LastDecodeTPS: 248.6,
			Phase:         "generating",
			Speculative:   true,
			CtxUsedTokens: 32500,
			CacheHitPct:   99.5,
		},
	})
	a.page = "dashboard"
	tt := show(t, a, 1440, 1200)
	tt.Advance(2 * time.Second)
	tt.Frame()
	for _, want := range []string{"248.6 tok/s", "2 / 2 忙", "并行 2 路", "MTP 加速", "2 路并行", "32.5K", "99.5%", "推理速度"} {
		if !hasTextPart(tt, want) {
			t.Errorf("dashboard missing %q; got %q", want, tt.Texts())
		}
	}
}

func TestColabAPIChannelSettingsAndWakeArgs(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	if a.assignBackend != "cli" {
		t.Fatalf("default assignBackend = %q, want cli", a.assignBackend)
	}
	a.setAssignBackend("api")
	if a.assignBackend != "api" || str(a.set.Load(), "colabAssignBackend", "") != "api" {
		t.Fatalf("assignBackend not persisted: %q", a.assignBackend)
	}
	if off := a.wakeOff(); !strings.Contains(off, "GCP Project ID") {
		t.Fatalf("wakeOff must require GCP Project ID in api mode: got %q", off)
	}
	a.gcpProject.Set("my-gcp-proj")
	a.saveGcpProject()
	if off := a.wakeOff(); off != "" {
		t.Fatalf("wakeOff with GCP Project ID set should be empty, got %q", off)
	}
	args := a.wakeArgs("G4", true)
	joined := strings.Join(args, " ")
	for _, want := range []string{"--grab", "--stdin-cancel", "--backend api", "--gcp-project my-gcp-proj"} {
		if !strings.Contains(joined, want) {
			t.Errorf("wakeArgs %q missing %q", joined, want)
		}
	}

	a.apiReason = "SERVICE_DISABLED"
	a.apiErr = "GCP 项目 my-gcp-proj 尚未启用 Colab API"
	a.apiConsoleURL = "https://console.cloud.google.com/apis/library/colaboratory.googleapis.com?project=my-gcp-proj"
	a.page = "connection"
	tt := show(t, a, 1280, 1000)
	tt.Advance(2 * time.Second)
	tt.Frame()
	for _, want := range []string{"申请通道", "Colab API (MCP)", "一键启用 Colab API", "打开 GCP 控制台"} {
		if !hasTextPart(tt, want) {
			t.Errorf("connection page missing %q; texts %q", want, tt.Texts())
		}
	}

	a.applyColabAPIResult(map[string]any{
		"ok":            true,
		"project":       "my-gcp-proj",
		"eligible_gpus": []any{"G4", "A100"},
	})
	a.changed()
	tt.Frame()
	if !hasTextPart(tt, "Colab API 已就绪 · 可用 GPU：G4, A100") {
		t.Errorf("connection page did not update to ready state; texts %q", tt.Texts())
	}
}

func TestComfyUIEngineShowsWebUIAndServiceAPI(t *testing.T) {
	a := fakeApp(t)
	a.catalog = append(a.catalog, Model{
		ID: "video-workflow", Engine: "comfyui", Name: "Video Workflow (ComfyUI)",
		Alias: "Video-Workflow-Comfy", SizeGB: 41.4, MinVRAMGB: 78.1, Tags: []string{"ComfyUI", "768p"},
	})
	a.status.LLM = &LLMServer{
		Online: true, State: modelReady, Alias: "Video-Workflow-Comfy", ModelID: "video-workflow",
		SlotsTotal: 1, SlotsBusy: 1, Phase: "prefill", CtxUsedTokens: 66, CacheHitPct: 0,
	}
	gpuUtil, gpuTemp, gpuPower, cpuUtil := 98.0, 64.0, 342.0, 27.0
	a.status.GPUUtilPct = &gpuUtil
	a.status.GPUTempC = &gpuTemp
	a.status.GPUPowerW = &gpuPower
	a.status.CPUUtilPct = &cpuUtil
	a.status.CPUCores = 16
	a.access.Llama = LlamaProbe{OK: true, Alias: "Video-Workflow-Comfy", SlotsTotal: 1, SlotsBusy: 1}
	tt := show(t, a, 1440, 1200)
	tt.Advance(2 * time.Second)
	for _, want := range []string{
		"打开 ComfyUI", "ComfyUI 网页", "工作流与媒体 API", "复制文档", "在线文档",
		"生成状态", "生成中", "并发槽位", "1 / 1 忙", "最近一次生成",
		"GPU 算力", "98%", "64°C · 342W", "CPU 占用", "27%", "16 核",
	} {
		if !hasTextPart(tt, want) {
			t.Errorf("comfyui dashboard missing %q; texts=%q", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"Prefill", "当前上下文", "缓存命中"} {
		if hasTextPart(tt, unwanted) {
			t.Errorf("comfyui dashboard should hide LLM metric %q; texts=%q", unwanted, tt.Texts())
		}
	}
	for _, txt := range tt.Texts() {
		if txt == "本机 MCP" {
			t.Errorf("comfyui model card should hide LLM metric label 本机 MCP; texts=%q", tt.Texts())
		}
	}
	if err := tt.Click("复制文档"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.clip, "/v2/video_generation") || !strings.Contains(a.clip, "Video-Workflow-Comfy") || !strings.Contains(a.clip, "<YOUR_API_KEY>") {
		t.Errorf("copied comfyui markdown doc missing expected fields: %q", a.clip)
	}
	a.openWeb()
	if len(a.opened) == 0 || !strings.HasSuffix(a.opened[len(a.opened)-1], "/?engine=comfyui") {
		t.Errorf("comfyui openWeb must bust stale LLM root cache: opened=%q", a.opened)
	}
	if w := wayInNamed(t, a, "Magpie"); w.state != "idle" {
		t.Errorf("Magpie should stay idle for comfyui engine: %+v", w)
	}
}

func TestSidebarCategoryFilter(t *testing.T) {
	a := fakeApp(t)
	if cats := a.modelCategories(); len(cats) != 0 {
		t.Fatalf("uncategorized catalog must not show filter pills: %v", cats)
	}
	a.catalog = append(a.catalog,
		Model{ID: "img-1", Engine: "comfyui", Category: "生图", Name: "Image Studio Model", Alias: "Img-1", Tags: []string{"ComfyUI", "生图"}},
		Model{ID: "vid-1", Engine: "comfyui", Category: "视频", Name: "Video Gen Model", Alias: "Vid-1", Tags: []string{"ComfyUI", "视频"}},
	)
	tt := show(t, a, 1440, 1000)
	for _, want := range []string{"筛选 全部", "筛选 对话", "筛选 生图", "筛选 视频"} {
		if !hasTextPart(tt, want) {
			t.Fatalf("missing category pill %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("筛选 生图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !hasTextPart(tt, "Image Studio Model") {
		t.Errorf("filtered rail should show 生图 model; texts=%q", tt.Texts())
	}
	if hasTextPart(tt, "Video Gen Model") {
		t.Errorf("filtered rail should hide 视频 model; texts=%q", tt.Texts())
	}
	if err := tt.Click("筛选 全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !hasTextPart(tt, "Video Gen Model") {
		t.Errorf("clearing filter should restore 视频 model; texts=%q", tt.Texts())
	}
}

func TestModelLoadWithoutInstanceOpensWakeGrabAndAutoLoad(t *testing.T) {
	a := fakeApp(t)
	stateIdle(a)
	a.gpu = "T4" // too small for an 85 GB model; popover must auto-select a GPU that fits
	big := a.modelByID("qwen38-huihui-v2")
	if big == nil {
		t.Fatal("fixture missing qwen38-huihui-v2")
	}
	big.MinVRAMGB = 85
	a.wakeLoadLast = false

	tt := show(t, a, 1440, 1000)
	tt.Advance(2 * time.Second)
	if err := tt.Click("加载 " + big.Name); err != nil {
		t.Fatalf("model load button should be clickable when idle: %v", err)
	}
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("唤醒并加载 " + big.Name) {
		t.Fatalf("wake-and-load popover did not open: %q", tt.Texts())
	}
	if !hasTextPart(tt, "需 ≥85G") {
		t.Errorf("undersized GPU warning missing in popover: %q", tt.Texts())
	}
	if err := tt.Click("确认唤醒并加载"); err != nil {
		t.Fatalf("confirm wake and load failed: %v", err)
	}
	tt.Frame()
	tt.Advance(time.Second)
	if !a.waking || a.grab == nil || a.wakeGPU != "G4" {
		t.Fatalf("expected continuous grab on G4: waking=%v grab=%v gpu=%q", a.waking, a.grab, a.wakeGPU)
	}
	if a.wakeLoadModel != big.ID || a.lastModel != big.ID {
		t.Fatalf("expected wakeLoadModel/lastModel=%q, got %q / %q", big.ID, a.wakeLoadModel, a.lastModel)
	}
	if a.wakeLoadLast {
		t.Error("one-shot grabAndLoad must not flip global wakeLoadLast preference")
	}
	wantArgs := []string{"wake", "--gpu", "G4", "--grab", "--stdin-cancel", "--load", big.ID}
	if got := a.wakeArgs("G4", true); !slices.Equal(got, wantArgs) {
		t.Errorf("wakeArgs = %q, want %q", got, wantArgs)
	}
	if !hasTextPart(tt, "抢到后自动加载："+big.Name) {
		t.Errorf("grab card should display pending auto-load model: %q", tt.Texts())
	}

	// Basalt models must require Blackwell (G4) both in the wake popover and when connected to L4.
	basalt := Model{ID: "b1", Engine: "basalt", Name: "Muse Basalt", MinVRAMGB: 20}
	if got := gpuFitReason("L4", basalt); got != "需 Blackwell (G4)" {
		t.Errorf("basalt on L4 reason = %q, want 需 Blackwell (G4)", got)
	}
	if got := defaultGPUForModel("L4", basalt); got != "G4" {
		t.Errorf("defaultGPUForModel(L4, basalt) = %q, want G4", got)
	}
	a2 := fakeApp(t)
	a2.acct.Accel = "L4"
	a2.status.GPUName = "NVIDIA L4"
	a2.status.VRAMTotal = 22.5
	if why := a2.modelVRAMOff(&basalt); !strings.Contains(why, "Blackwell") {
		t.Errorf("modelVRAMOff for basalt on L4 = %q, want Blackwell error", why)
	}
	a2.status.LLM = &LLMServer{State: modelOff, Online: false}
	a2.status.TaskMessage = "Muse 启动失败 (exit=1)，请查看实时控制台日志。"
	if h := a2.modelHeadline(); h.text != "模型启动失败" || !strings.Contains(h.hint, "exit=1") {
		t.Errorf("failed boot load should surface TaskMessage in headline: %+v", h)
	}
}
