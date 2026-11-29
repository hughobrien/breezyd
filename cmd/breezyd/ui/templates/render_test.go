// SPDX-License-Identifier: GPL-3.0-or-later

package templates

import (
	"context"
	"encoding/json"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hughobrien/breezyd/cmd/breezyd/ui"
)

var update = flag.Bool("update", false, "update golden files")

func loadView(t *testing.T, name string) ui.DeviceView {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var v ui.DeviceView
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestLayout(t *testing.T) {
	var sb strings.Builder
	d := LayoutData{StyleHash: "abc123def0", DatastarVersion: "1.0.1"}
	if err := Layout(d).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	// FOUC script must appear before the stylesheet link.
	scriptIdx := strings.Index(got, "localStorage.getItem")
	linkIdx := strings.Index(got, `<link rel="stylesheet"`)
	if scriptIdx < 0 || linkIdx < 0 || scriptIdx > linkIdx {
		t.Fatalf("FOUC script not before stylesheet link\n%s", got)
	}
	wantContains := []string{
		`/ui/style-abc123def0.css`,
		`/ui/vendor/datastar-1.0.1.min.js`,
		`data-init="@get('/ui/sse')"`,
		`<summary><h1>breezyd</h1></summary>`,
		`data-theme-set="light"`,
		`data-theme-set="dark"`,
		`data-theme-set="auto"`,
		// Page-shell skeleton markers (G-web-5 from #131): the action-error
		// sink and the empty initial-state device-list container.
		`id="global-error-banner"`,
		`aria-live="polite"`,
		`id="device-list"`,
		`class="grid"`,
		// Theme-picker IIFE markers (G-web-6 from #131): bfcache-restore
		// guard, the theme-write/clear pair, and the data-theme-set hook
		// the IIFE listens for. Keeps the inline IIFE from silently
		// disappearing during a layout refactor.
		`picker.open = false`,
		`localStorage.setItem('theme'`,
		`localStorage.removeItem('theme')`,
		`data-theme-set`,
		// SSE debug instrumentation in the theme popout (closes #191).
		// $debug signals seeded on body, document-level event listeners
		// bump them, theme-picker popout reads them. Pin the signal seed
		// shape and the popout rows so a layout refactor doesn't silently
		// drop the debug surface.
		`&#34;debug&#34;:{&#34;events&#34;:0,&#34;lastEventAt&#34;:0,&#34;now&#34;:0}`,
		`data-on:datastar-fetch__document`,
		`data-on-interval__duration.1s`,
		`<dl class="sse-debug"`,
		`$debug.lastEventAt`,
		`$debug.events`,
		`function effPower`, // bridges timer-active state where $power stays 0
	}
	wantAbsent := []string{
		`htmx`,
		`legacy.js`,
		`dashboard.js`,
		`every 5s`,
		`hx-ext`,
	}
	for _, w := range wantContains {
		if !strings.Contains(got, w) {
			t.Errorf("layout missing %q", w)
		}
	}
	for _, w := range wantAbsent {
		if strings.Contains(got, w) {
			t.Errorf("layout unexpectedly contains %q", w)
		}
	}
}

// TestScheduleRow pins behaviors that were issue regressions:
//
//   - #42: the 'at' input is a native timepicker (type="time"), not a
//     free text field.
//   - #44 (handler): when the action is "off", the pct input has no
//     value (an empty fan percent is the truthful read for an off row,
//     and the handler accepts empty pct iff action=="off").
//   - #44 (editor sync): the action <select> carries an inline
//     data-on:change handler that mirrors value/readonly on the
//     pct <input> when the user toggles action, and every pct input
//     stashes a sane fallback in data-orig-pct so toggling back from
//     "off" restores a valid value.
//   - #66 (last-edited restore): the pct <input> carries a data-on:change
//     handler that updates data-orig-pct on every commit, so off→on
//     restores the user's last edit rather than the server-render value.
//
// Note on attribute escaping: templ HTML-escapes single quotes in
// dynamic attribute values to &#39; (string-interpolated values via
// `data-on:change={ expr }`). Static literal attributes like
// `data-on:click="evt.target.closest('tr').remove()"` are emitted
// verbatim. We pin the &#39;-escaped form for the change handler.
func TestScheduleRow(t *testing.T) {
	cases := []struct {
		name        string
		entry       ui.ScheduleEntryView
		wantValueP  string
		wantOrigPct string // expected data-orig-pct attribute value
		notWant     []string
	}{
		{
			name:        "regen row keeps pct value",
			entry:       ui.ScheduleEntryView{At: "08:00", Action: "regeneration", Pct: 60},
			wantValueP:  `value="60"`,
			wantOrigPct: `data-orig-pct="60"`,
		},
		{
			name:        "off row has empty pct value but stashes 50 fallback",
			entry:       ui.ScheduleEntryView{At: "23:00", Action: "off", Pct: 0},
			wantValueP:  `value=""`,
			wantOrigPct: `data-orig-pct="50"`,
		},
		{
			name:        "min-range pct rendered as orig-pct",
			entry:       ui.ScheduleEntryView{At: "06:00", Action: "ventilation", Pct: 10},
			wantValueP:  `value="10"`,
			wantOrigPct: `data-orig-pct="10"`,
		},
		{
			name:        "max-range pct rendered as orig-pct",
			entry:       ui.ScheduleEntryView{At: "12:00", Action: "supply", Pct: 100},
			wantValueP:  `value="100"`,
			wantOrigPct: `data-orig-pct="100"`,
		},
		{
			name:        "out-of-range pct falls back to 50 in orig-pct",
			entry:       ui.ScheduleEntryView{At: "15:00", Action: "regeneration", Pct: 5},
			wantValueP:  `value="5"`,
			wantOrigPct: `data-orig-pct="50"`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var sb strings.Builder
			if err := ScheduleRow("alpha", c.entry).Render(context.Background(), &sb); err != nil {
				t.Fatal(err)
			}
			got := sb.String()
			if !strings.Contains(got, `type="time"`) || !strings.Contains(got, `name="at"`) {
				t.Errorf("at input is not a timepicker (issue #42 regression)\n%s", got)
			}
			if !strings.Contains(got, c.wantValueP) {
				t.Errorf("pct input missing %s\n%s", c.wantValueP, got)
			}
			if !strings.Contains(got, c.wantOrigPct) {
				t.Errorf("pct input missing %s (issue #44 editor-sync regression)\n%s", c.wantOrigPct, got)
			}
			// The action select carries the scheduleActionChangeExpr (which includes the autosave PUT).
			if !strings.Contains(got, `name="action"`) {
				t.Errorf("action select missing name attribute\n%s", got)
			}
			// The pct input carries the schedulePctChangeExpr (update orig-pct + autosave).
			if !strings.Contains(got, `name="pct"`) {
				t.Errorf("pct input missing name attribute\n%s", got)
			}
			for _, n := range c.notWant {
				if strings.Contains(got, n) {
					t.Errorf("pct input unexpectedly contains %s (issue #44 regression)\n%s", n, got)
				}
			}
		})
	}
}

// TestScheduleRow_DeleteButton pins the per-row delete button's
// click handler — removes the row, and when no rows remain, also
// unticks + disables the form's "enabled" checkbox to mirror the
// backend's forced-off invariant. The delete also triggers an autosave
// PUT so server state stays in sync with the DOM. A typo or a rewrite
// that regresses to a no-op silently breaks delete-row.
func TestScheduleRow_DeleteButton(t *testing.T) {
	var sb strings.Builder
	entry := ui.ScheduleEntryView{At: "08:00", Action: "regeneration", Pct: 60}
	if err := ScheduleRow("alpha", entry).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	// Templ HTML-encodes single quotes inside attribute values.
	wantContains := []string{
		`tr.remove()`,
		`form.querySelectorAll(&#39;tbody tr&#39;).length === 0`,
		`cb.checked = false; cb.disabled = true`,
		// The delete handler must also trigger autosave (PUT the form).
		`/ui/devices/alpha/schedule`,
	}
	for _, want := range wantContains {
		if !strings.Contains(got, want) {
			t.Errorf("delete button missing fragment %q\n--- got ---\n%s", want, got)
		}
	}
	if !strings.Contains(got, `class="del"`) {
		t.Errorf("delete button missing .del class\n%s", got)
	}
	if !strings.Contains(got, `type="button"`) {
		t.Errorf("delete button missing type=button (would submit the form)\n%s", got)
	}
}

// TestRenderScheduleBlock_AlwaysEditable pins that a ScheduleBlock with
// one entry renders row inputs (time/action/pct) rather than static text.
func TestRenderScheduleBlock_AlwaysEditable(t *testing.T) {
	var sb strings.Builder
	sv := ui.ScheduleView{
		Present: true,
		Enabled: true,
		Entries: []ui.ScheduleEntryView{
			{At: "08:00", Action: "regeneration", Pct: 60},
		},
	}
	if err := ScheduleBlock("alpha", sv, false).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	// Every row must have the three editable inputs.
	if !strings.Contains(got, `<input type="time"`) {
		t.Errorf("ScheduleBlock missing time input\n%s", got)
	}
	if !strings.Contains(got, `<select`) && !strings.Contains(got, `name="action"`) {
		t.Errorf("ScheduleBlock missing action select\n%s", got)
	}
	if !strings.Contains(got, `name="pct"`) {
		t.Errorf("ScheduleBlock missing pct input\n%s", got)
	}
	// Must also have the + add row button.
	if !strings.Contains(got, `+ add row`) {
		t.Errorf("ScheduleBlock missing + add row button\n%s", got)
	}
	// data-attr:data-edit must be present for the push-pipeline filter.
	if !strings.Contains(got, `data-attr:data-edit=`) {
		t.Errorf("ScheduleBlock missing data-attr:data-edit binding\n%s", got)
	}
}

// TestRenderScheduleBlock_Empty pins that an empty ScheduleBlock renders
// the + add row button and the empty <tbody class="schedule-edit-tbody">
// anchor (needed so getUIScheduleNewRow's SSE patch can append to it),
// but no row inputs. The .schedule-table-empty class on the table
// hides the thead via CSS so the visual is still "+ add row only."
func TestRenderScheduleBlock_Empty(t *testing.T) {
	var sb strings.Builder
	sv := ui.ScheduleView{Present: true}
	if err := ScheduleBlock("alpha", sv, false).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	if !strings.Contains(got, `+ add row`) {
		t.Errorf("empty ScheduleBlock missing + add row button\n%s", got)
	}
	if !strings.Contains(got, `tbody class="schedule-edit-tbody"`) {
		t.Errorf("empty ScheduleBlock must still render the tbody anchor so new-row SSE append targets it\n%s", got)
	}
	if !strings.Contains(got, `schedule-table-empty`) {
		t.Errorf("empty ScheduleBlock must carry the .schedule-table-empty class so CSS hides the thead\n%s", got)
	}
	if strings.Contains(got, `name="at"`) {
		t.Errorf("empty ScheduleBlock must not render at inputs\n%s", got)
	}
	if strings.Contains(got, `name="action"`) {
		t.Errorf("empty ScheduleBlock must not render action selects\n%s", got)
	}
}

// TestSchedulePctOrigValue pins the fallback logic feeding data-orig-pct
// directly. Redundant with TestScheduleEditRow's wantOrigPct cases, but
// fast and useful when the helper itself changes.
func TestSchedulePctOrigValue(t *testing.T) {
	cases := []struct {
		name string
		pct  int
		want string
	}{
		{"zero (off-row sentinel)", 0, "50"},
		{"below min", 5, "50"},
		{"min boundary", 10, "10"},
		{"mid range", 60, "60"},
		{"max boundary", 100, "100"},
		{"above max", 150, "50"},
		{"negative", -1, "50"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := schedulePctOrigValue(ui.ScheduleEntryView{Pct: c.pct})
			if got != c.want {
				t.Errorf("schedulePctOrigValue(Pct=%d) = %q; want %q", c.pct, got, c.want)
			}
		})
	}
}

// TestInfoDetails_ActiveFault pins the rendering of a device with an
// active fault (FaultLevel != "none") and the soiled-filter / fault path
// that flips NeedsAttention. A focused contract is more useful here
// than a golden because failures point at the fault-path code instead
// of "golden mismatch" against a fixture that combines several
// unrelated states.
//
// Behaviors pinned (see SPECIFICATION-web.md "Card states: Fault"):
//   - The faults kvRow shows the FaultLevel string verbatim.
//   - The reset-faults action button is wired to /ui/devices/<name>/reset-faults.
//   - When NeedsAttention is true, the InfoDetails block carries the
//     "alert" class (CSS uses .device-info.alert > summary > h2 to
//     tint the device name red).
//   - When NeedsAttention is false, the "alert" class is absent.
func TestInfoDetails_ActiveFault(t *testing.T) {
	cases := []struct {
		name           string
		faultLevel     string
		needsAttention bool
		wantAlertClass bool
	}{
		{"alarm + needs attention", "alarm", true, true},
		{"warning + needs attention", "warning", true, true},
		{"none + clear", "none", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := ui.DeviceView{
				Name:           "alpha",
				FaultLevel:     c.faultLevel,
				NeedsAttention: c.needsAttention,
				FilterStatus:   "clean",
			}
			var sb strings.Builder
			if err := InfoDetails(v).Render(context.Background(), &sb); err != nil {
				t.Fatal(err)
			}
			got := sb.String()

			// faults kvRow shows the level verbatim. kvRowWithAction
			// emits a space between the key and value spans (templ
			// inserts whitespace between sibling lines in the .templ
			// source), so we match the space-separated form.
			wantRow := `<span class="k">faults</span> <span>` + c.faultLevel + `</span>`
			if !strings.Contains(got, wantRow) {
				t.Errorf("missing faults row %q\n%s", wantRow, got)
			}

			// reset-faults button wired to the right endpoint.
			wantPost := `/ui/devices/alpha/reset-faults`
			if !strings.Contains(got, wantPost) {
				t.Errorf("missing reset-faults POST URL %q\n%s", wantPost, got)
			}

			// alert class presence tracks NeedsAttention.
			hasAlert := strings.Contains(got, ` class="device-info alert"`)
			if hasAlert != c.wantAlertClass {
				t.Errorf("alert class presence = %v, want %v\n%s", hasAlert, c.wantAlertClass, got)
			}
		})
	}
}

var (
	htmlSpace      = regexp.MustCompile(`\s+`)
	htmlTagEdge    = regexp.MustCompile(`\s*([<>])\s*`)
	htmlSelfClosed = strings.NewReplacer("/>", ">")
)

// normalizeHTML reduces markup to what a formatter cannot change: runs of
// whitespace become one space, whitespace beside a tag delimiter is dropped,
// and "<br/>" equals "<br>". Attribute values and text are untouched.
func normalizeHTML(s string) string {
	s = htmlSpace.ReplaceAllString(s, " ")
	s = htmlTagEdge.ReplaceAllString(s, "$1")
	return strings.TrimSpace(htmlSelfClosed.Replace(s))
}

// TestDeviceCardGolden is a tripwire for unintended large-shape changes
// to DeviceCard's outer HTML — block ordering, conditional block
// presence, page-level attribute drift. Per-feature contracts
// (TestInfoDetails_ActiveFault, TestRenderSensorsBlock_FormattedValues,
// TestRenderScheduleBlock_AlertWarnFooter, TestRenderControlsBlock_*,
// TestRenderUnreachableCard, TestRenderBlocks_DetailsOpenBinding) own
// the per-shape semantics; this test exists for layout-level regressions
// only.
//
// Two shapes pinned: `healthy` (regen, all five blocks populated) and
// `stale` (Stale=true, non-regen → no energy, no schedule — the conditional-
// block omission case). The unreachable shape is fully covered by
// TestRenderUnreachableCard's structural walk; no golden adds value
// over that.
//
// The goldens are stored formatted (biome, so a change reads as a diff and the
// lint covers them), and both sides are compared through normalizeHTML, which
// ignores whitespace around tags: markup, attributes and text must match, the
// layout of the file need not. Update with
//
//	nix develop -c sh -c 'go test ./cmd/breezyd/ui/templates -run TestDeviceCardGolden -update &&
//	  biome format --write cmd/breezyd/ui/templates/testdata/golden_*.html'
func TestDeviceCardGolden(t *testing.T) {
	cases := []string{"snapshot_healthy", "snapshot_stale"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			view := loadView(t, name)
			var sb strings.Builder
			if err := DeviceCard(view).Render(context.Background(), &sb); err != nil {
				t.Fatal(err)
			}
			got := sb.String()
			goldenPath := filepath.Join("testdata", "golden_"+strings.TrimPrefix(name, "snapshot_")+".html")
			if *update {
				if err := os.WriteFile(goldenPath, []byte(got), 0644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatal(err)
			}
			if normalizeHTML(string(want)) != normalizeHTML(got) {
				t.Errorf("golden mismatch for %s\n--- got ---\n%s\n--- want ---\n%s", name, got, string(want))
			}
		})
	}
}

func TestRenderDeviceCard_ReactiveOuter(t *testing.T) {
	v := loadView(t, "snapshot_settling")
	var sb strings.Builder
	if err := DeviceCard(v).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	wantContains := []string{
		`data-class:stale="$stale.` + v.Name + `"`,
		`data-attr:data-speed-mode="$speedMode.` + v.Name + `"`,
		`data-attr:data-airflow-mode="$airflowMode.` + v.Name + `"`,
		`data-show="$stale.` + v.Name + `"`,
		`&#34;sensorsAlert&#34;`,
		`&#34;speedMode&#34;`,
		`data-block="info"`,
	}
	wantAbsent := []string{
		`data-speed-mode="manual"`,
		`data-speed-mode="preset1"`,
		`class="card stale"`,
	}
	for _, s := range wantContains {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in card render", s)
		}
	}
	for _, s := range wantAbsent {
		if strings.Contains(got, s) {
			t.Errorf("unexpected %q in card render", s)
		}
	}
}

func TestRenderBlocks_DataBlockMarkers(t *testing.T) {
	v := loadView(t, "snapshot_settling")
	var sb strings.Builder
	if err := DeviceCard(v).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	for _, s := range []string{
		`data-block="info"`,
		`data-block="energy"`,
		`data-block="sensors"`,
		`data-block="schedule"`,
		`data-block="controls"`,
		`data-class:alert="$sensorsAlert.` + v.Name + `"`,
	} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in card render", s)
		}
	}
	// Plain sensor cells get data-sensor-cell="<key>".
	for _, k := range []string{"recovery", "supply", "exhaust", "supply_regen", "exhaust_regen", "delta_supply", "delta_exhaust", "supply_rpm", "exhaust_rpm"} {
		want := `data-sensor-cell="` + k + `"`
		if !strings.Contains(got, want) {
			t.Errorf("missing plain cell marker %q", want)
		}
	}
	// Controls block reactive data-edit binding, scoped per-device so the
	// preset editor on one card doesn't light up data-edit on siblings.
	// The attribute is dynamic-interpolated so single quotes are HTML-
	// escaped to &#39; in the rendered output.
	if !strings.Contains(got, `data-attr:data-edit="$editor.`+v.Name+` !== 0 ? &#39;true&#39; : null"`) {
		t.Errorf("controls reactive data-edit binding missing")
	}
}

// TestRenderBlocks_DetailsOpenBinding pins that every collapsible
// <details> block in the card pairs `data-attr:open="$detailsOpen.<name>.<key>"`
// on the <details> with `data-on:click="$detailsOpen.<name>.<key> = !$detailsOpen.<name>.<key>"`
// on its <summary>. The pair makes user-toggled and signal-driven open state
// consistent: the click flips the signal, the browser also toggles the open
// attribute, and data-attr:open re-applies the (now-matching) signal so
// nothing reverts. A `data-on:toggle` writeback would not work because
// datastar's MutationObserver-driven re-evaluation runs before the toggle
// event fires (see #118).
//
// Bindings are scoped per-device (e.g. $detailsOpen.attic.sensors) so
// toggling one card's section does not flip the same section on sibling
// cards. See #25 and detailsOpenBinding / detailsOpenToggle helpers.
//
// See SPECIFICATION-web.md "Open/close binding pair". Regressed once
// during the htmx → datastar migration; pinning here keeps it caught at
// unit-test speed.
func TestRenderBlocks_DetailsOpenBinding(t *testing.T) {
	v := loadView(t, "snapshot_settling")
	// v.Name is "attic" — the device-name prefix in every binding.
	name := v.Name
	cases := []struct {
		block      string
		wantAttr   string
		wantToggle string
		render     func() (string, error)
	}{
		{
			block:      "info",
			wantAttr:   `data-attr:open="$detailsOpen.` + name + `.info"`,
			wantToggle: `data-on:click="$detailsOpen.` + name + `.info = !$detailsOpen.` + name + `.info"`,
			render: func() (string, error) {
				var sb strings.Builder
				err := InfoDetails(v).Render(context.Background(), &sb)
				return sb.String(), err
			},
		},
		{
			block:      "sensors",
			wantAttr:   `data-attr:open="$detailsOpen.` + name + `.sensors"`,
			wantToggle: `data-on:click="$detailsOpen.` + name + `.sensors = !$detailsOpen.` + name + `.sensors"`,
			render: func() (string, error) {
				var sb strings.Builder
				err := SensorsBlock(v.Name, v.Sensors).Render(context.Background(), &sb)
				return sb.String(), err
			},
		},
		{
			block:      "energy",
			wantAttr:   `data-attr:open="$detailsOpen.` + name + `.energy"`,
			wantToggle: `data-on:click="$detailsOpen.` + name + `.energy = !$detailsOpen.` + name + `.energy"`,
			render: func() (string, error) {
				var sb strings.Builder
				err := EnergyBlock(v.Name, v.Energy).Render(context.Background(), &sb)
				return sb.String(), err
			},
		},
		{
			block:      "schedule",
			wantAttr:   `data-attr:open="$detailsOpen.` + name + `.schedule"`,
			wantToggle: `data-on:click="$detailsOpen.` + name + `.schedule = !$detailsOpen.` + name + `.schedule"`,
			render: func() (string, error) {
				var sb strings.Builder
				err := ScheduleBlock(v.Name, v.Schedule, v.Stale).Render(context.Background(), &sb)
				return sb.String(), err
			},
		},
	}
	for _, c := range cases {
		t.Run(c.block, func(t *testing.T) {
			got, err := c.render()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, c.wantAttr) {
				t.Errorf("%s block missing %q\n%s", c.block, c.wantAttr, got)
			}
			if !strings.Contains(got, c.wantToggle) {
				t.Errorf("%s block missing %q\n%s", c.block, c.wantToggle, got)
			}
		})
	}
}

// TestRenderSensorsBlock_FormattedValues pins that SensorsBlock formats
// HumidityPct as `<n>%` and CO2PPM as `<n> ppm` for a fixture view. The
// equivalent Playwright assertion previously lived in dashboard.spec.ts
// ("sensor block surfaces live values") but that test was a static-render
// check dressed up as an integration test — moved here per #64. The
// live-from-daemon path is still covered by the @smoke test and by the
// SSE-push tests.
// TestRenderUnreachableCard pins the placeholder card rendered when a
// device is configured but has never polled successfully. It must not
// emit any of the four collapsible block markers (info / energy /
// sensors / schedule) or the controls block — the unreachable card is
// header + IP/serial + a warn line, nothing more.
func TestRenderUnreachableCard(t *testing.T) {
	v := ui.DeviceView{
		Name:        "office",
		IP:          "192.168.1.42:4000",
		Serial:      "BREEZY9876",
		Unreachable: true,
	}
	var sb strings.Builder
	if err := DeviceCard(v).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	wantContains := []string{
		`class="card unreachable"`,
		`data-device="office"`,
		`192.168.1.42:4000`, // IP rendered in kvRow
		`BREEZY9876`,        // serial rendered in kvRow
		`unreachable`,       // badge text
	}
	wantAbsent := []string{
		`data-block="info"`,
		`data-block="energy"`,
		`data-block="sensors"`,
		`data-block="schedule"`,
		`data-block="controls"`,
		`<details`, // no collapsible blocks at all
	}
	for _, s := range wantContains {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in unreachable card render", s)
		}
	}
	for _, s := range wantAbsent {
		if strings.Contains(got, s) {
			t.Errorf("unexpected %q in unreachable card render", s)
		}
	}
}

// TestRenderControlsBlock_StaleDisablesEveryControl pins that when
// v.Stale is true, every interactive control (button + input) in the
// controls block carries the disabled attribute. A regression here lets
// the user fire actions against a stale device, generating spurious
// 502s. We compare against the Stale=false baseline to avoid coupling
// to the exact button count.
func TestRenderControlsBlock_StaleDisablesEveryControl(t *testing.T) {
	// Construct a view with every conditional branch in ControlsBlock
	// active: speed_mode=manual + special_mode=off renders the MODE
	// chips and manual slider.
	mk := func(stale bool) ui.DeviceView {
		return ui.DeviceView{
			Name:        "alpha",
			SpeedMode:   "manual",
			SpecialMode: "off",
			AirflowMode: "regeneration",
			ManualPct:   30,
			Preset1:     ui.PresetView{Supply: 30, Extract: 30},
			Preset2:     ui.PresetView{Supply: 50, Extract: 50},
			Preset3:     ui.PresetView{Supply: 70, Extract: 70},
			Stale:       stale,
		}
	}

	render := func(v ui.DeviceView) string {
		var sb strings.Builder
		if err := ControlsBlock(v).Render(context.Background(), &sb); err != nil {
			t.Fatal(err)
		}
		return sb.String()
	}

	stale := render(mk(true))

	// Walk every <button> open-tag and assert it carries `disabled`.
	// findOpenTags returns the slice of substrings between each `<TAG`
	// and the matching `>`, i.e. the literal attribute soup the browser
	// will parse.
	openTags := func(html, tag string) []string {
		needle := "<" + tag
		var out []string
		idx := 0
		for {
			start := strings.Index(html[idx:], needle)
			if start < 0 {
				break
			}
			start += idx
			end := strings.Index(html[start:], ">")
			if end < 0 {
				break
			}
			end += start
			out = append(out, html[start:end+1])
			idx = end + 1
		}
		return out
	}

	buttonTags := openTags(stale, "button")
	if len(buttonTags) < 5 {
		t.Fatalf("test view should produce ≥5 buttons (preset×3 + mode×4 + timer×2 + heater + manual + ...); got %d", len(buttonTags))
	}
	for i, tag := range buttonTags {
		if !strings.Contains(tag, "disabled") {
			t.Errorf("stale button #%d missing disabled: %s", i, tag)
		}
	}

	// And the healthy render must not emit disabled at all.
	healthy := render(mk(false))
	if strings.Contains(healthy, " disabled") {
		t.Errorf("healthy controls block must not emit disabled; got: %s", healthy)
	}
}

func TestRenderSensorsBlock_FormattedValues(t *testing.T) {
	s := ui.SensorsView{HumidityPct: 54, CO2PPM: 1175}
	var sb strings.Builder
	if err := SensorsBlock("alpha", s).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	for _, want := range []string{"54%", "1175 ppm"} {
		if !strings.Contains(got, want) {
			t.Errorf("sensors render missing %q\n%s", want, got)
		}
	}
}

// TestRenderControls_NoColonFormDataBind pins the controls block against
// the lowercase trap of colon-keyed `data-bind:<camelCaseKey>`: HTML
// attribute names are lowercased by the parser, so `data-bind:manualPct`
// is parsed as `data-bind:manualpct` — a key that doesn't auto-camelCase
// (no hyphens to flip) — and datastar autocreates a separate
// `$manualpct` signal. Expressions that read the camelCase signal see
// the stale initial seed. See #116.
//
// The boolean checkboxes (automode, matchSpeeds) still use value-form
// `data-bind="<key>"`, which preserves casing in the value position.
// The manual slider used to bind via `data-bind="_manualPct.<name>"`
// but no longer does — datastar's data-bind plugin synthesizes change
// events during signal→input syncs, which produced phantom no-op POSTs
// (see manualSliderRow's doc-comment for the full failure mode).
// Today the slider uses data-effect for signal→input and data-on:input
// for input→signal; the change handler reads evt.target.value directly.
// See #26 (live val display), #116 (no colon-form), and the 2026-05-12
// follow-up that replaced data-bind with the effect/input split.
func TestRenderControls_NoColonFormDataBind(t *testing.T) {
	v := loadView(t, "snapshot_manual")
	var sb strings.Builder
	if err := ControlsBlock(v).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	wantContains := []string{
		// Booleans use value-form data-bind, scoped per-device.
		`data-bind="automode.` + v.Name + `"`,
		`data-bind="matchSpeeds.` + v.Name + `"`,
		// Manual slider/input reads evt.target.value in the change handler
		// (parseInt + clamp), then posts the clamped scalar. The key
		// invariant is that the wire value comes from the DOM element,
		// not a stale signal (closes #116).
		`parseInt(evt.target.value, 10)`,
		`{manual: v}`,
		// Manual slider mirrors the per-card signal via data-effect
		// (signal → input.value, no event dispatch) and data-on:input
		// (input → signal, live during drag).
		`data-effect="el.value = $_manualPct.` + v.Name + `;"`,
		`data-on:input="$_manualPct.` + v.Name + ` = parseInt(evt.target.value, 10);"`,
	}
	wantAbsent := []string{
		// Colon-form for any camelCase signal silently lowercases the key.
		`data-bind:manualPct`,
		`data-bind:matchSpeeds`,
		`data-bind:automode`,
		// Must not bind to the plain $manualPct (unscoped) signal.
		`data-bind="manualPct"`,
		`{manual: $manualPct}`,
		// Unscoped automode/matchSpeeds would leak across cards.
		`data-bind="automode"`,
		`data-bind="matchSpeeds"`,
		// data-bind on the manual slider was retired 2026-05-12 because
		// the plugin fires phantom change events during signal→input
		// syncs that produce no-op POSTs (see manualSliderRow's
		// doc-comment).
		`data-bind="_manualPct.`,
	}
	for _, s := range wantContains {
		if !strings.Contains(got, s) {
			t.Errorf("controls render missing %q", s)
		}
	}
	for _, s := range wantAbsent {
		if strings.Contains(got, s) {
			t.Errorf("controls render has forbidden form %q", s)
		}
	}

	// Spec: automode and matchSpeeds toggles are pure client-side state.
	// Walk each `data-bind="<key>.<name>"` checkbox tag and assert it
	// carries neither @post nor data-on:change — accidentally adding
	// either would generate spurious daemon traffic on every toggle.
	for _, key := range []string{"automode", "matchSpeeds"} {
		needle := `data-bind="` + key + `.` + v.Name + `"`
		idx := strings.Index(got, needle)
		if idx < 0 {
			continue // missing marker is already caught by wantContains above
		}
		// Find the surrounding <input> open-tag.
		start := strings.LastIndex(got[:idx], "<input")
		if start < 0 {
			t.Errorf("could not locate <input> open tag for %s", key)
			continue
		}
		end := strings.Index(got[idx:], ">")
		if end < 0 {
			t.Errorf("unterminated <input> tag for %s", key)
			continue
		}
		tag := got[start : idx+end+1]
		if strings.Contains(tag, "@post") {
			t.Errorf("%s checkbox must not @post (client-only state); tag=%s", key, tag)
		}
		if strings.Contains(tag, "data-on:change") {
			t.Errorf("%s checkbox must not have data-on:change (client-only state); tag=%s", key, tag)
		}
	}
}

// TestRenderScheduleBlock_AlertWarnFooter pins that the read variant
// renders a `<div class="warn">` footer when the schedule's last fire
// failed (Alert=true plus a LastApply with the error). Without it,
// daemon-reported scheduler failures would be invisible to the user.
func TestRenderScheduleBlock_AlertWarnFooter(t *testing.T) {
	var sb strings.Builder
	sv := ui.ScheduleView{
		Present:   true,
		Enabled:   true,
		Alert:     true,
		LastApply: &ui.LastApplyView{At: "08:00", Err: "device_unreachable"},
	}
	if err := ScheduleBlock("alpha", sv, false).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	if !strings.Contains(got, `class="warn"`) {
		t.Errorf("ScheduleBlock missing warn footer when Alert=true; got=%q", got)
	}
	if !strings.Contains(got, "device_unreachable") {
		t.Errorf("ScheduleBlock warn footer must include LastApply.Err; got=%q", got)
	}

	// Negative: with Alert=false the warn footer must not render.
	var sb2 strings.Builder
	sv2 := ui.ScheduleView{Present: true, Enabled: true, Alert: false}
	if err := ScheduleBlock("alpha", sv2, false).Render(context.Background(), &sb2); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb2.String(), `class="warn"`) {
		t.Errorf("ScheduleBlock must not render warn footer when Alert=false; got=%q", sb2.String())
	}
}

func TestRenderThresholdEdit_HasDataEdit(t *testing.T) {
	var sb strings.Builder
	if err := SensorThresholdEdit("alpha", "co2", "eCO₂", 400, 2000, 10, 800, true, false).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	if !strings.Contains(got, `data-edit="true"`) {
		t.Errorf("SensorThresholdEdit missing data-edit; got=%q", got)
	}
	if !strings.Contains(got, `data-sensor-cell="co2"`) {
		t.Errorf("SensorThresholdEdit missing data-sensor-cell; got=%q", got)
	}
	// Cancel button (`✕`) must point at the read URL (no /edit suffix)
	// so clicking it swaps the edit cell back to its read variant. A
	// typo that targets the edit URL again would leave the user stuck
	// in the editor with no way out except form submit. templ escapes
	// the single quotes to &#39; in dynamic-attribute output.
	if !strings.Contains(got, `@get(&#39;/ui/devices/alpha/threshold/co2&#39;)`) {
		t.Errorf("SensorThresholdEdit cancel button must @get the read URL; got=%q", got)
	}
	// Negative: must not contain a cancel pointing at the edit URL.
	if strings.Contains(got, `@get(&#39;/ui/devices/alpha/threshold/co2/edit&#39;)`) {
		t.Errorf("SensorThresholdEdit must not @get the /edit URL on cancel; got=%q", got)
	}
}

// TestPresetClickExpr pins the active-only-expand behavior of the preset
// chip click handler, now built on top of clickAction. The editor toggles
// only when the clicked chip is the currently-active preset; clicking a
// non-active chip selects it (clickAction writes $speedMode optimistically
// + the speedMode cascade clears $specialMode) without expanding. The
// wasActive snapshot is captured BEFORE clickAction's primary write, so
// the editor-toggle check uses pre-click signal state.
//
// Strict equality (===) matters in the wasActive check because the JS
// engine handles stringified-vs-numeric edge cases — `==` would coerce
// and match unexpectedly when the seed type drifted (see G-web-8).
func TestPresetClickExpr(t *testing.T) {
	got := presetClickExpr("alpha", 2)
	want := "const wasActive = ($specialMode.alpha === 'off' && $speedMode.alpha === 'preset2'); $editor.alpha = wasActive ? ($editor.alpha === 2 ? 0 : 2) : 0; const __next = 'preset2'; $speedMode.alpha = __next; $specialMode.alpha = 'off'; $specialModeRemainingSeconds.alpha = 0; @post('/ui/devices/alpha/speed', {payload: {preset: 2}})"
	if got != want {
		t.Errorf("presetClickExpr(alpha, 2):\n  got: %s\n want: %s", got, want)
	}
	// Negative: must use strict equality, not loose.
	if strings.Contains(got, "$editor.alpha == 2") {
		t.Errorf("presetClickExpr must use strict equality (===), got: %s", got)
	}
	// Negative: must scope $editor per-device, not unscoped.
	if strings.Contains(got, "$editor =") || strings.Contains(got, "$editor ===") {
		t.Errorf("presetClickExpr must scope $editor per-device; got: %s", got)
	}
}

// TestTimerClickExpr_FromInactive pins the from-inactive branch:
// reset the duration editor to 'off' (so re-clicking the OTHER
// timer chip while THIS one has its editor open closes it
// synchronously), seed the countdown signal from the per-mode
// duration, then delegate to clickAction (power-on cascade reading
// $specialMode + POST).
func TestTimerClickExpr_FromInactive(t *testing.T) {
	got := timerClickExpr("alpha", "night")
	// Structure: const wasActive = ...; if (wasActive) {...} else {...inactive...}
	mustContain := []string{
		"const wasActive = ($specialMode.alpha === 'night')",
		// Inactive branch:
		"$durationEditor.alpha = 'off'",
		"$specialModeRemainingSeconds.alpha = $nightDurationSeconds.alpha",
		"$specialMode.alpha = ",                                      // clickAction's primary write
		"if ($specialMode.alpha !== 'off') { $power.alpha = true; }", // power-on cascade
		"@post('/ui/devices/alpha/timer'",
	}
	for _, s := range mustContain {
		if !strings.Contains(got, s) {
			t.Errorf("timerClickExpr(alpha, night) missing %q\ngot: %s", s, got)
		}
	}
}

// TestTimerClickExpr_TogglesEditor_WhenActive pins the from-active
// branch: toggle $durationEditor between mode and 'off'. NO signal
// flip on $specialMode (timer stays running), NO @post('/timer').
func TestTimerClickExpr_TogglesEditor_WhenActive(t *testing.T) {
	got := timerClickExpr("alpha", "turbo")
	// Active-branch fingerprint: the durationEditor toggle ternary
	// keyed on the CURRENT $durationEditor value (not specialMode)
	// so a third click closes the open editor.
	want := "$durationEditor.alpha = ($durationEditor.alpha === 'turbo') ? 'off' : 'turbo'"
	if !strings.Contains(got, want) {
		t.Errorf("timerClickExpr(alpha, turbo) missing editor toggle %q\ngot: %s", want, got)
	}
	// And the active branch must NOT contain any /timer POST.
	if !strings.Contains(got, "if (wasActive)") {
		t.Fatalf("expected if (wasActive) branch in expression, got: %s", got)
	}
	start := strings.Index(got, "if (wasActive)")
	end := strings.Index(got, "} else {")
	if end <= start {
		t.Fatalf("expected wasActive/else structure, got: %s", got)
	}
	activeBranch := got[start:end]
	if strings.Contains(activeBranch, "@post('/ui/devices/alpha/timer'") {
		t.Errorf("active branch must not POST /timer; got: %s", activeBranch)
	}
}

// TestTimerGroupCloseEditorEffect pins the data-effect expression
// that closes a stale duration editor (one whose mode no longer
// matches the active special mode). One rule covers every closure
// path: cascade-driven (preset/manual click), power-off, scheduler-
// driven deactivation, server-pushed mode change.
func TestTimerGroupCloseEditorEffect(t *testing.T) {
	got := timerGroupCloseEditorEffect("alpha")
	want := "if ($durationEditor.alpha !== 'off' && $durationEditor.alpha !== $specialMode.alpha) $durationEditor.alpha = 'off'"
	if got != want {
		t.Errorf("timerGroupCloseEditorEffect(alpha):\n  got: %s\n want: %s", got, want)
	}
}

// TestPresetSliderExpr pins the full data-on:change expression for one
// (name, n, side) tuple. Locks the four implied-mode branches without
// a browser:
//
//   - $automode.<name> → 'ventilation'
//   - both ≥ 10 → 'regeneration'
//   - sup=0, ext≥10 → 'extract'
//   - sup≥10, ext=0 → 'supply'
//
// Plus the 1..9 → 0 snap, the matchSpeeds mirror, and the per-device
// per-preset scoping ($preset.<name>[n].{supply,extract} reads). The
// per-device nesting is what stops dragging on one card from moving
// another card's slider in lockstep.
func TestPresetSliderExpr_SupplyN2(t *testing.T) {
	got := presetSliderExpr("alpha", 2, "supply")
	want := "let raw = parseInt(evt.target.value, 10); " +
		"if (isNaN(raw)) raw = 0; " +
		"raw = Math.max(0, Math.min(100, raw)); " +
		"let v = (raw > 0 && raw < 10) ? 0 : raw; " +
		"evt.target.value = v; " +
		"$preset.alpha[2].supply = v; if ($matchSpeeds.alpha) $preset.alpha[2].extract = v; " +
		"let sup = $preset.alpha[2].supply, ext = $preset.alpha[2].extract; " +
		"if (sup >= 10 && ext >= 10) @post('/ui/devices/alpha/preset', {payload: {preset: 2, supply: sup, extract: ext}}); " +
		"let implied = null; " +
		"if ($automode.alpha) implied = 'ventilation'; " +
		"else if (sup >= 10 && ext >= 10) implied = 'regeneration'; " +
		"else if (sup === 0 && ext >= 10) implied = 'extract'; " +
		"else if (sup >= 10 && ext === 0) implied = 'supply'; " +
		"if (implied && $speedMode.alpha === 'preset2' && $airflowMode.alpha !== implied) " +
		"@post('/ui/devices/alpha/mode', {payload: {mode: implied}});"
	if got != want {
		t.Errorf("presetSliderExpr(alpha, 2, supply):\n  got: %s\n want: %s", got, want)
	}
}

// TestPresetSliderExpr_ExtractMirrorsCorrectly pins that the extract
// side mirrors to supply (not the other way around). Without this,
// dragging the extract slider with $matchSpeeds.<name>=true would
// silently fail to update the supply side.
func TestPresetSliderExpr_ExtractMirrorsCorrectly(t *testing.T) {
	got := presetSliderExpr("alpha", 1, "extract")
	if !strings.Contains(got, "$preset.alpha[1].extract = v;") {
		t.Errorf("extract slider must self-update extract; got: %s", got)
	}
	if !strings.Contains(got, "if ($matchSpeeds.alpha) $preset.alpha[1].supply = v;") {
		t.Errorf("extract slider must mirror to supply when matchSpeeds.<name>; got: %s", got)
	}
}

// TestInitialCardSignals_StaticFlagsAndDetailsOpen pins the static UI
// flags and detailsOpen defaults baked into every card's data-signals
// seed. The runtime fields (stale / speedMode / etc.) are covered by
// TestCardSignalsFor_JSON below; this pins the static half.
//
// Every static-flag signal is namespaced per-device:
// $automode.<name> / $matchSpeeds.<name> / $editor.<name> /
// $detailsOpen.<name>.<section>. Toggling one card's flag does not flip
// the same flag on siblings. See #25 (detailsOpen), #29 + #216
// (runtime fields), and the present fix (editor/automode/matchSpeeds/preset).
func TestInitialCardSignals_StaticFlagsAndDetailsOpen(t *testing.T) {
	v := ui.DeviceView{
		// Doesn't matter: only static fields under test.
		Name: "alpha",
	}
	raw := initialCardSignals(v)
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal: %v\nseed: %s", err, raw)
	}

	// Each static flag is a nested map keyed by device name.
	checkNestedBool := func(key string, want bool) {
		outer, ok := got[key].(map[string]any)
		if !ok {
			t.Errorf("%s: want object, got %T", key, got[key])
			return
		}
		if outer[v.Name] != want {
			t.Errorf("%s.%s: want %v, got %v", key, v.Name, want, outer[v.Name])
		}
	}
	checkNestedBool("automode", false)
	checkNestedBool("matchSpeeds", true)

	// editor is an int — json.Unmarshal lands it as float64.
	editorOuter, ok := got["editor"].(map[string]any)
	if !ok {
		t.Errorf("editor: want object, got %T", got["editor"])
	} else if editorOuter[v.Name] != float64(0) {
		t.Errorf("editor.%s: want 0, got %v", v.Name, editorOuter[v.Name])
	}

	// detailsOpen is a nested map: {"alpha": {"info":false, ...}}
	detailsOuter, ok := got["detailsOpen"].(map[string]any)
	if !ok {
		t.Fatalf("detailsOpen: want object, got %T", got["detailsOpen"])
	}
	details, ok := detailsOuter[v.Name].(map[string]any)
	if !ok {
		t.Fatalf("detailsOpen.%s: want object, got %T", v.Name, detailsOuter[v.Name])
	}
	wantOpen := map[string]bool{
		"info":     false,
		"sensors":  true, // intentional: sensors block defaults open
		"energy":   false,
		"schedule": false,
	}
	for k, w := range wantOpen {
		if details[k] != w {
			t.Errorf("detailsOpen.%s.%s: want %v, got %v", v.Name, k, w, details[k])
		}
	}

	// New: durationEditor defaults to closed ("off").
	deOuter, ok := got["durationEditor"].(map[string]any)
	if !ok {
		t.Fatalf("durationEditor: want object, got %T", got["durationEditor"])
	}
	if deOuter[v.Name] != "off" {
		t.Errorf("durationEditor.%s: want \"off\", got %v", v.Name, deOuter[v.Name])
	}

	// New: _durationEdit seeds per-mode {hours, minutes} from view durations.
	// For v with zero durations, all four values land at 0.
	editOuter, ok := got["_durationEdit"].(map[string]any)
	if !ok {
		t.Fatalf("_durationEdit: want object, got %T", got["_durationEdit"])
	}
	editPer, ok := editOuter[v.Name].(map[string]any)
	if !ok {
		t.Fatalf("_durationEdit.%s: want object, got %T", v.Name, editOuter[v.Name])
	}
	for _, mode := range []string{"night", "turbo"} {
		m, ok := editPer[mode].(map[string]any)
		if !ok {
			t.Fatalf("_durationEdit.%s.%s: want object, got %T", v.Name, mode, editPer[mode])
		}
		if m["hours"] != float64(0) || m["minutes"] != float64(0) {
			t.Errorf("_durationEdit.%s.%s: want {0, 0}, got %v", v.Name, mode, m)
		}
	}
}

// TestInitialCardSignals_DurationEditSeed pins the per-mode hours/minutes
// split derived from v.NightDurationSeconds / v.TurboDurationSeconds. The
// editor's number inputs are two-way-bound to these signals so the seed
// must arrive as JSON numbers, not strings (datastar's data-bind would
// silently flip type otherwise).
func TestInitialCardSignals_DurationEditSeed(t *testing.T) {
	v := ui.DeviceView{
		Name:                 "alpha",
		NightDurationSeconds: 8 * 3600,       // 8h 0m
		TurboDurationSeconds: 4*3600 + 30*60, // 4h 30m
	}
	raw := initialCardSignals(v)
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal: %v\nseed: %s", err, raw)
	}
	editOuter, ok := got["_durationEdit"].(map[string]any)
	if !ok {
		t.Fatalf("_durationEdit: want object, got %T", got["_durationEdit"])
	}
	editPer, ok := editOuter[v.Name].(map[string]any)
	if !ok {
		t.Fatalf("_durationEdit.%s: want object, got %T", v.Name, editOuter[v.Name])
	}
	cases := []struct {
		mode      string
		wantHours float64
		wantMins  float64
	}{
		{"night", 8, 0},
		{"turbo", 4, 30},
	}
	for _, tc := range cases {
		m, ok := editPer[tc.mode].(map[string]any)
		if !ok {
			t.Fatalf("_durationEdit.%s.%s: want object, got %T", v.Name, tc.mode, editPer[tc.mode])
		}
		if m["hours"] != tc.wantHours {
			t.Errorf("_durationEdit.%s.%s.hours: want %v, got %v", v.Name, tc.mode, tc.wantHours, m["hours"])
		}
		if m["minutes"] != tc.wantMins {
			t.Errorf("_durationEdit.%s.%s.minutes: want %v, got %v", v.Name, tc.mode, tc.wantMins, m["minutes"])
		}
	}
}

// TestInitialCardSignals_PresetSeedTypedAsNumber pins that
// preset.<name>.<n>.{supply,extract} is seeded as a JSON number, not a
// string. If the seed ever drifted to strings, datastar's data-bind on
// the preset sliders would silently flip type; mid-drag reseeds would
// clobber the user's in-progress value with a string. Spec calls this
// out explicitly.
//
// Preset is nested under the device name so dragging one card's slider
// does not move another card's matching slider via shared signal state.
func TestInitialCardSignals_PresetSeedTypedAsNumber(t *testing.T) {
	v := ui.DeviceView{
		Name:    "alpha",
		Preset1: ui.PresetView{Supply: 30, Extract: 40},
		Preset2: ui.PresetView{Supply: 50, Extract: 60},
		Preset3: ui.PresetView{Supply: -1, Extract: 70}, // -1 sentinel maps to 50
	}
	raw := initialCardSignals(v)
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal: %v\nseed: %s", err, raw)
	}
	presetOuter, ok := got["preset"].(map[string]any)
	if !ok {
		t.Fatalf("preset: want object, got %T", got["preset"])
	}
	preset, ok := presetOuter[v.Name].(map[string]any)
	if !ok {
		t.Fatalf("preset.%s: want object, got %T", v.Name, presetOuter[v.Name])
	}

	for _, n := range []string{"1", "2", "3"} {
		entry, ok := preset[n].(map[string]any)
		if !ok {
			t.Errorf("preset.%s.%s: want object, got %T", v.Name, n, preset[n])
			continue
		}
		for _, side := range []string{"supply", "extract"} {
			val := entry[side]
			if _, ok := val.(float64); !ok {
				t.Errorf("preset.%s.%s.%s: want JSON number, got %T (%v)", v.Name, n, side, val, val)
			}
		}
	}

	// Spot-check: -1 sentinel mapped to 50.
	if preset["3"].(map[string]any)["supply"] != float64(50) {
		t.Errorf("preset.%s.3.supply: want 50 (sentinel-mapped), got %v", v.Name, preset["3"].(map[string]any)["supply"])
	}
	// Spot-check: real value passed through.
	if preset["1"].(map[string]any)["supply"] != float64(30) {
		t.Errorf("preset.%s.1.supply: want 30, got %v", v.Name, preset["1"].(map[string]any)["supply"])
	}
}

// TestRenderControlsBlock_ReactiveAriaPressed pins that every interactive
// button in the controls block reads its aria-pressed from a per-device
// signal rather than rendering a static "true"/"false" attribute. The
// push pipeline filters controls-block HTML patches with :not([data-edit])
// in push_render.go, so while a preset editor is open the controls
// markup is frozen — only signal-bound bindings update in response to
// server-side state changes.
//
// Regressed once: clicking "manual" then a preset chip left the manual
// button highlighted because its static aria-pressed never refreshed.
// Pinning the data-attr form here keeps it caught at unit-test speed.
func TestRenderControlsBlock_ReactiveAriaPressed(t *testing.T) {
	v := loadView(t, "snapshot_manual")
	var sb strings.Builder
	if err := ControlsBlock(v).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	name := v.Name
	wantContains := []string{
		// SPEED row — gated on $specialMode === 'off' so a running timer
		// de-highlights the previously-selected speed chip. templ escapes
		// the && to &amp;&amp; in dynamic attribute values.
		`data-attr:aria-pressed="$specialMode.` + name + ` === &#39;off&#39; &amp;&amp; $speedMode.` + name + ` === &#39;preset1&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$specialMode.` + name + ` === &#39;off&#39; &amp;&amp; $speedMode.` + name + ` === &#39;preset2&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$specialMode.` + name + ` === &#39;off&#39; &amp;&amp; $speedMode.` + name + ` === &#39;preset3&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$specialMode.` + name + ` === &#39;off&#39; &amp;&amp; $speedMode.` + name + ` === &#39;manual&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		// MODE row (rendered because snapshot_manual is SpeedMode=manual + SpecialMode=off)
		`data-attr:aria-pressed="$airflowMode.` + name + ` === &#39;ventilation&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$airflowMode.` + name + ` === &#39;regeneration&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$airflowMode.` + name + ` === &#39;supply&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$airflowMode.` + name + ` === &#39;extract&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		// TIMER row
		`data-attr:aria-pressed="$specialMode.` + name + ` === &#39;night&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		`data-attr:aria-pressed="$specialMode.` + name + ` === &#39;turbo&#39; ? &#39;true&#39; : &#39;false&#39;"`,
		// HEATER
		`data-attr:aria-pressed="$heater.` + name + ` ? &#39;true&#39; : &#39;false&#39;"`,
	}
	wantAbsent := []string{
		// Static aria-pressed on any chip would be a regression — once
		// the controls-block patch is filtered out by an open editor,
		// the static value gets stuck.
		`aria-pressed="true"`,
		`aria-pressed="false"`,
	}
	for _, s := range wantContains {
		if !strings.Contains(got, s) {
			t.Errorf("controls missing reactive aria binding: %s", s)
		}
	}
	for _, s := range wantAbsent {
		if strings.Contains(got, s) {
			t.Errorf("controls has forbidden static aria binding: %s", s)
		}
	}
}

// TestRenderControlsBlock_ReactiveClickHandlers pins that the timer and
// heater click handlers read the live signal rather than baking in the
// server-render snapshot value. Necessary so toggling these while a
// preset editor is open (controls-block patch filtered out) produces
// the right POST body.
func TestRenderControlsBlock_ReactiveClickHandlers(t *testing.T) {
	v := loadView(t, "snapshot_manual")
	var sb strings.Builder
	if err := ControlsBlock(v).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	got := sb.String()
	name := v.Name
	wantContains := []string{
		// Timer: wasActive-branching click handler. From-inactive branch
		// seeds countdown from per-mode duration signal, then delegates
		// to clickAction (power-on cascade + POST). From-active branch
		// toggles $durationEditor without any $specialMode write or POST.
		`const wasActive = ($specialMode.` + name + ` === &#39;night&#39;)`,
		`$durationEditor.` + name + ` = &#39;off&#39;`,
		`$specialModeRemainingSeconds.` + name + ` = $nightDurationSeconds.` + name,
		`if ($specialMode.` + name + ` !== &#39;off&#39;) { $power.` + name + ` = true; }`,
		`@post(&#39;/ui/devices/` + name + `/timer&#39;,`,
		`const wasActive = ($specialMode.` + name + ` === &#39;turbo&#39;)`,
		`$durationEditor.` + name + ` = ($durationEditor.` + name + ` === &#39;turbo&#39;) ? &#39;off&#39; : &#39;turbo&#39;`,
		// Heater toggle: clickAction emits __next from the toggle on
		// $heater (no cascade — heater is independent). The POST payload
		// reads __next so the wire value matches the just-written local.
		`const __next = !$heater.` + name,
		`$heater.` + name + ` = __next`,
		`@post(&#39;/ui/devices/` + name + `/heater&#39;, {payload: {on: __next}})`,
	}
	wantAbsent := []string{
		// Static {on: true} / {on: false} for heater would be stale once
		// the controls-block HTML patch gets filtered out.
		`{on: true}`,
		`{on: false}`,
		// {mode: 'off'} must never appear as a POST payload — deactivation
		// now happens only via preset/manual/power-off cascades, not in-chip.
		`{mode: &#39;off&#39;}`,
		// Old pre-clickAction shape — `var active = ...` toggle would
		// re-evaluate against the just-mutated $specialMode in the POST
		// payload. The migration replaces it with clickAction's __next.
		`var active = $specialMode.` + name,
	}
	for _, s := range wantContains {
		if !strings.Contains(got, s) {
			t.Errorf("controls missing reactive click handler: %s", s)
		}
	}
	for _, s := range wantAbsent {
		if strings.Contains(got, s) {
			t.Errorf("controls has forbidden static click handler: %s", s)
		}
	}
}

func TestCardSignalsFor_JSON(t *testing.T) {
	v := ui.DeviceView{
		Name:        "alpha",
		Stale:       true,
		Power:       true,
		SpeedMode:   "manual",
		AirflowMode: "regeneration",
		SpecialMode: "night",
		Heater:      true,
		LastPollAge: "12s",
		Sensors:     ui.SensorsView{AlertActive: true},
	}
	got, err := ui.MarshalCardSignals(v)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(got, &back); err != nil {
		t.Fatal(err)
	}
	// Each field is now a map keyed by device name (per-device namespacing,
	// same pattern as $detailsOpen from PR #215). The patch-signals event
	// carries only this device's sub-key; datastar deep-merges it so sibling
	// cards' values are preserved.
	getStr := func(key string) string {
		m, ok := back[key].(map[string]any)
		if !ok {
			t.Errorf("%q: want map[string]any, got %T (%v)", key, back[key], back[key])
			return ""
		}
		s, ok := m[v.Name].(string)
		if !ok {
			t.Errorf("%q.%s: want string, got %T (%v)", key, v.Name, m[v.Name], m[v.Name])
		}
		return s
	}
	getBool := func(key string) bool {
		m, ok := back[key].(map[string]any)
		if !ok {
			t.Errorf("%q: want map[string]any, got %T (%v)", key, back[key], back[key])
			return false
		}
		b, ok := m[v.Name].(bool)
		if !ok {
			t.Errorf("%q.%s: want bool, got %T (%v)", key, v.Name, m[v.Name], m[v.Name])
		}
		return b
	}
	if got := getBool("stale"); got != true {
		t.Errorf("stale.%s: got %v, want true", v.Name, got)
	}
	if got := getBool("power"); got != true {
		t.Errorf("power.%s: got %v, want true", v.Name, got)
	}
	if got := getStr("speedMode"); got != "manual" {
		t.Errorf("speedMode.%s: got %q, want %q", v.Name, got, "manual")
	}
	if got := getStr("airflowMode"); got != "regeneration" {
		t.Errorf("airflowMode.%s: got %q, want %q", v.Name, got, "regeneration")
	}
	if got := getStr("specialMode"); got != "night" {
		t.Errorf("specialMode.%s: got %q, want %q", v.Name, got, "night")
	}
	if got := getBool("heater"); got != true {
		t.Errorf("heater.%s: got %v, want true", v.Name, got)
	}
	if got := getStr("lastPollAge"); got != "12s" {
		t.Errorf("lastPollAge.%s: got %q, want %q", v.Name, got, "12s")
	}
	if got := getBool("sensorsAlert"); got != true {
		t.Errorf("sensorsAlert.%s: got %v, want true", v.Name, got)
	}
}

// TestCascades_SpeedModeClearsTimer locks the firmware invariant probed
// on 2026-05-11: writing any speed_mode value clears the timer (param
// 0x0007). The cascade mirrors that on the client so sibling bindings
// (the night/turbo chips) de-light optimistically.
func TestCascades_SpeedModeClearsTimer(t *testing.T) {
	got := cascades["speedMode"]("alpha")
	want := "$specialMode.alpha = 'off'; $specialModeRemainingSeconds.alpha = 0;"
	if got != want {
		t.Errorf("speedMode cascade:\n  got: %s\n want: %s", got, want)
	}
}

// TestCascades_SpecialModeActivatePowersOn locks the handler invariant:
// activating a timer also writes power=on. The cascade reads the
// just-mutated $specialMode signal directly — at runtime, the primary
// write has set $specialMode to the new value, and this guard fires
// only when that value is non-'off'.
func TestCascades_SpecialModeActivatePowersOn(t *testing.T) {
	got := cascades["specialMode"]("alpha")
	want := "if ($specialMode.alpha !== 'off') { $power.alpha = true; }"
	if got != want {
		t.Errorf("specialMode cascade:\n  got: %s\n want: %s", got, want)
	}
}

// TestCascades_PowerOffClearsTimer locks the handler invariant: writing
// power=off also clears the timer. The cascade reads the just-mutated
// $power signal directly.
func TestCascades_PowerOffClearsTimer(t *testing.T) {
	got := cascades["power"]("alpha")
	want := "if (!$power.alpha) { $specialMode.alpha = 'off'; $specialModeRemainingSeconds.alpha = 0; }"
	if got != want {
		t.Errorf("power cascade:\n  got: %s\n want: %s", got, want)
	}
}

// TestCascades_AirflowModeNil pins the explicit "no cascade" decision —
// removing this entry would make the AllWritableSignalsCovered test
// fail, but we want a separate assertion documenting that this nil-ness
// is deliberate (firmware probe confirmed timer survives mode writes).
func TestCascades_AirflowModeNil(t *testing.T) {
	if cascades["airflowMode"] != nil {
		t.Errorf("airflowMode cascade should be nil (firmware leaves timer alone); got non-nil")
	}
}

// TestCascades_HeaterNil similarly pins the heater "no cascade" decision.
func TestCascades_HeaterNil(t *testing.T) {
	if cascades["heater"] != nil {
		t.Errorf("heater cascade should be nil (no cross-signal effects); got non-nil")
	}
}

// TestCascadeTable_AllWritableSignalsCovered is the keystone: every
// signal that a click handler writes optimistically MUST appear in
// the cascades map (with nil if there's deliberately no cascade).
// The test parses the templates package's .go files (including the
// generated *_templ.go), walks every clickAction(...) call, extracts
// the second argument when it's a string literal, and asserts that
// signal is registered. A new writable signal added via clickAction
// without a corresponding cascades entry becomes a CI failure rather
// than a UI bug.
//
// Non-literal second arguments (e.g. variables) would slip past this
// check, but the click-handler convention is to pass a literal — the
// signal name belongs to the design contract, not runtime data.
func TestCascadeTable_AllWritableSignalsCovered(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read templates dir: %v", err)
	}
	signals := map[string]token.Position{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			// Skip dirs, non-Go files, and our own tests (the test's
			// want-strings would otherwise self-reference and produce
			// false signals).
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			ident, ok := call.Fun.(*ast.Ident)
			if !ok || ident.Name != "clickAction" {
				return true
			}
			if len(call.Args) < 2 {
				return true
			}
			lit, ok := call.Args[1].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				// Non-literal signal arg — can't statically check.
				// If this ever fires, either pass a literal here or
				// extend the test to track the variable's value.
				t.Logf("clickAction at %s: 2nd arg is not a string literal (%T) — skipping coverage check", fset.Position(call.Pos()), call.Args[1])
				return true
			}
			unquoted, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				t.Errorf("clickAction at %s: cannot unquote 2nd arg %q: %v", fset.Position(call.Pos()), lit.Value, uerr)
				return true
			}
			if _, dup := signals[unquoted]; !dup {
				signals[unquoted] = fset.Position(call.Pos())
			}
			return true
		})
	}
	if len(signals) == 0 {
		t.Fatalf("no clickAction calls found — either the walker is broken or no click handler uses clickAction yet")
	}
	for sig, pos := range signals {
		if _, ok := cascades[sig]; !ok {
			t.Errorf("signal %q is written by clickAction at %s but not registered in cascades — add an entry (use nil for no cascade)", sig, pos)
		}
	}
}

// TestClickAction_NoCascade pins the structure of a click-action
// expression for a signal whose cascade is nil (heater). Expected
// shape: __next const, primary write, POST. No cascade segment.
// Callers reference __next in payload to send the new value to the
// server without re-reading the just-mutated signal.
func TestClickAction_NoCascade(t *testing.T) {
	got := clickAction("alpha", "heater", "!$heater.alpha",
		"/ui/devices/alpha/heater", "{on: __next}")
	want := "const __next = !$heater.alpha; $heater.alpha = __next; @post('/ui/devices/alpha/heater', {payload: {on: __next}})"
	if got != want {
		t.Errorf("clickAction (no cascade):\n  got: %s\n want: %s", got, want)
	}
}

// TestClickAction_WithCascade pins the structure for a signal with a
// cascade (specialMode → power-on guard). Expected shape: __next const,
// primary write, cascade (reads the just-mutated signal), POST — joined
// by single spaces.
func TestClickAction_WithCascade(t *testing.T) {
	got := clickAction("alpha", "specialMode", "'night'",
		"/ui/devices/alpha/timer", "{mode: __next}")
	want := "const __next = 'night'; $specialMode.alpha = __next; if ($specialMode.alpha !== 'off') { $power.alpha = true; } @post('/ui/devices/alpha/timer', {payload: {mode: __next}})"
	if got != want {
		t.Errorf("clickAction (with cascade):\n  got: %s\n want: %s", got, want)
	}
}

// TestClickAction_NoPayload pins the empty-payload form: postActionExpr
// emits @post('url') without a {payload: ...} when payload is "". This
// path is used by reset-faults / reset-filter style buttons that send
// no body (covered by other helpers, not clickAction in this plan, but
// the no-payload code path stays exercised for completeness).
func TestClickAction_NoPayload(t *testing.T) {
	got := clickAction("alpha", "heater", "!$heater.alpha",
		"/ui/devices/alpha/heater", "")
	want := "const __next = !$heater.alpha; $heater.alpha = __next; @post('/ui/devices/alpha/heater')"
	if got != want {
		t.Errorf("clickAction (no payload):\n  got: %s\n want: %s", got, want)
	}
}

// TestClickAction_UnknownSignalPanics is the canary: adding a click
// handler that writes an unregistered signal must crash the build
// (template render) immediately, not silently emit a half-formed
// expression.
func TestClickAction_UnknownSignalPanics(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("clickAction should panic for unknown signal, but didn't")
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, "unknown signal") {
			t.Errorf("panic message should mention 'unknown signal', got: %v", r)
		}
	}()
	_ = clickAction("alpha", "notARealSignal", "true", "/x", "")
}

// TestPowerButtonExpr pins the structure after the clickAction
// migration: __next const, primary $power toggle, power cascade (reads
// $power, clears timer on transition to off), POST with __next.
func TestPowerButtonExpr(t *testing.T) {
	v := ui.DeviceView{Name: "alpha"}
	got := powerButtonExpr(v)
	want := "const __next = !$power.alpha; $power.alpha = __next; if (!$power.alpha) { $specialMode.alpha = 'off'; $specialModeRemainingSeconds.alpha = 0; } @post('/ui/devices/alpha/power', {payload: {on: __next}})"
	if got != want {
		t.Errorf("powerButtonExpr:\n  got: %s\n want: %s", got, want)
	}
}

// TestTimerDurationEditor_ChangeExpr pins the centred-editor input
// handler: clamp h/m, snap (0,0)→(0,1), mirror to remaining + per-mode
// duration signals, POST the new value. Per-device per-mode scoping
// keeps multi-card edits independent.
func TestTimerDurationEditor_ChangeExpr(t *testing.T) {
	got := timerDurationChangeExpr("alpha", "night")
	mustContain := []string{
		"let h = parseInt($_durationEdit.alpha.night.hours, 10)",
		"let m = parseInt($_durationEdit.alpha.night.minutes, 10)",
		"if (isNaN(h)) h = 0",
		"if (isNaN(m)) m = 0",
		"h = Math.max(0, Math.min(23, h))",
		"m = Math.max(0, Math.min(59, m))",
		"if (h === 0 && m === 0) m = 1",
		"$_durationEdit.alpha.night.hours = h",
		"$_durationEdit.alpha.night.minutes = m",
		"$specialModeRemainingSeconds.alpha = h * 3600 + m * 60",
		"$nightDurationSeconds.alpha = h * 3600 + m * 60",
		"@post('/ui/devices/alpha/timer-duration'",
		"{mode: 'night', hours: h, minutes: m}",
	}
	for _, s := range mustContain {
		if !strings.Contains(got, s) {
			t.Errorf("timerDurationChangeExpr(alpha, night) missing %q\ngot: %s", s, got)
		}
	}
}

func TestTimerDurationEditor_ChangeExpr_Turbo(t *testing.T) {
	got := timerDurationChangeExpr("beta", "turbo")
	mustContain := []string{
		"$_durationEdit.beta.turbo.hours",
		"$turboDurationSeconds.beta = h * 3600 + m * 60",
		"@post('/ui/devices/beta/timer-duration'",
		"{mode: 'turbo', hours: h, minutes: m}",
	}
	for _, s := range mustContain {
		if !strings.Contains(got, s) {
			t.Errorf("timerDurationChangeExpr(beta, turbo) missing %q\ngot: %s", s, got)
		}
	}
}
