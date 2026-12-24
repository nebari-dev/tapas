package brandkit

import (
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// repo is the repository's root, two folders above this package.
const repo = "../.."

func TestTheDefaultThemeIsOneOfTheThemes(t *testing.T) {
	t.Parallel()
	names := Names()
	if !slices.Contains(names, Default) {
		t.Fatalf("Names() = %v, without the default %q", names, Default)
	}
	if !slices.IsSorted(names) {
		t.Fatalf("Names() = %v is not sorted", names)
	}
	if !Known(Default) || Known("no-such-theme") || Known("") {
		t.Fatalf("Known: default %v, unknown %v, empty %v", Known(Default), Known("no-such-theme"), Known(""))
	}
	th, ok := Get(Default)
	if !ok || th.Name != Default || th.Title == "" {
		t.Fatalf("Get(%q) = %+v, %v", Default, th, ok)
	}
}

// luminance is the WCAG relative luminance of a #rrggbb color.
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	var ch [3]float64
	for i := range ch {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatalf("color %q: %v", hex, err)
		}
		c := float64(n) / 255
		if c <= 0.04045 {
			ch[i] = c / 12.92
		} else {
			ch[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*ch[0] + 0.7152*ch[1] + 0.0722*ch[2]
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := luminance(t, a), luminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Text an app writes in a theme's colors can be read: WCAG AA for body
// text (4.5:1), in the light and the dark palette.
func TestEveryThemeCanBeRead(t *testing.T) {
	t.Parallel()
	for _, th := range All() {
		for mode, p := range map[string]Palette{"light": th.Light, "dark": th.Dark} {
			for _, pair := range []struct{ what, fg, bg string }{
				{"text on the page", p.Text, p.Bg},
				{"text on a card", p.Text, p.Surface},
				{"text on a field", p.Text, p.Subtle},
				{"muted text on the page", p.TextMuted, p.Bg},
				{"muted text on a card", p.TextMuted, p.Surface},
				{"a button's label", p.OnAccent, p.Accent},
				{"a link on the page", p.Link, p.Bg},
				{"a link on a card", p.Link, p.Surface},
				{"text on the soft accent", p.Text, p.AccentSoft},
			} {
				if c := contrast(t, pair.fg, pair.bg); c < 4.5 {
					t.Errorf("%s %s: %s is %s on %s, %.2f:1, under 4.5:1", th.Name, mode, pair.what, pair.fg, pair.bg, c)
				}
			}
		}
	}
}

// The kit the pods get (pod/files/brand) is what the themes generate: run
// `go generate ./internal/brandkit` after changing a theme.
func TestTheKitInThePodFilesIsCurrent(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(repo, KitDir)
	want := Files()
	for name, content := range want {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Errorf("%s: %v (run go generate ./internal/brandkit)", name, err)
			continue
		}
		if string(got) != content {
			t.Errorf("%s is not what the themes generate (run go generate ./internal/brandkit)", name)
		}
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if _, ok := want[filepath.ToSlash(rel)]; !ok {
			t.Errorf("%s is in the kit and no theme generates it", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEveryThemeHasItsFiles(t *testing.T) {
	t.Parallel()
	files := Files()
	for _, th := range All() {
		for _, f := range []string{"theme.css", "tokens.json", "env", "plotly-light.json", "plotly-dark.json"} {
			if files["themes/"+th.Name+"/"+f] == "" {
				t.Errorf("theme %s has no %s", th.Name, f)
			}
		}
	}
}

// A page that includes theme.css is light or dark as the viewer's system
// is, and an app that sets data-theme on its root picks one.
func TestThemeCSSHasBothPalettes(t *testing.T) {
	t.Parallel()
	for _, th := range All() {
		css := th.CSS()
		light, rest, ok := strings.Cut(css, "@media (prefers-color-scheme: dark)")
		if !ok {
			t.Fatalf("%s: theme.css has no dark media query", th.Name)
		}
		if !strings.Contains(light, "--brand-bg: "+th.Light.Bg+";") || !strings.Contains(light, "--brand-accent: "+th.Light.Accent+";") {
			t.Errorf("%s: the light palette is not before the dark media query", th.Name)
		}
		if !strings.Contains(rest, "--brand-bg: "+th.Dark.Bg+";") || !strings.Contains(rest, "--brand-accent: "+th.Dark.Accent+";") {
			t.Errorf("%s: the dark palette is not in theme.css", th.Name)
		}
		for _, sel := range []string{`:root:not([data-theme="light"])`, `:root[data-theme="dark"]`} {
			if !strings.Contains(rest, sel) {
				t.Errorf("%s: theme.css has no %s", th.Name, sel)
			}
		}
		if !strings.Contains(css, "--brand-font-sans: "+th.Fonts.Sans+";") {
			t.Errorf("%s: theme.css does not name the sans font", th.Name)
		}
		for i, c := range th.Light.Chart {
			if !strings.Contains(light, "--brand-chart-"+strconv.Itoa(i+1)+": "+c+";") {
				t.Errorf("%s: chart color %d is not in the light palette", th.Name, i+1)
			}
		}
	}
}

// tokens.json is the theme as code reads it.
func TestTokensJSONIsTheTheme(t *testing.T) {
	t.Parallel()
	for _, th := range All() {
		var got Theme
		if err := json.Unmarshal([]byte(th.Tokens()), &got); err != nil {
			t.Fatalf("%s: %v", th.Name, err)
		}
		if got.Name != th.Name || got.Light.Accent != th.Light.Accent || got.Dark.Bg != th.Dark.Bg || !slices.Equal(got.Light.Chart, th.Light.Chart) || got.Fonts != th.Fonts {
			t.Errorf("%s: tokens.json = %+v", th.Name, got)
		}
	}
}

var envLine = regexp.MustCompile(`^[A-Z][A-Z0-9_]*=[^'\\$` + "`" + `]+$`)

// pod-user.sh reads env one NAME=value line at a time and exports the value
// as it is written, so no line may need a shell to read it. Streamlit reads
// a list of colors from its environment as a JSON array.
func TestEnvIsPlainLinesForStreamlit(t *testing.T) {
	t.Parallel()
	for _, th := range All() {
		env := th.Env()
		if !strings.HasSuffix(env, "\n") {
			t.Errorf("%s: env does not end with a new line", th.Name)
		}
		got := map[string]string{}
		for _, line := range strings.Split(strings.TrimSuffix(env, "\n"), "\n") {
			if !envLine.MatchString(line) {
				t.Errorf("%s: env line %q is not a plain NAME=value", th.Name, line)
				continue
			}
			k, v, _ := strings.Cut(line, "=")
			got[k] = v
		}
		for mode, p := range map[string]Palette{"LIGHT": th.Light, "DARK": th.Dark} {
			var chart []string
			if err := json.Unmarshal([]byte(got["STREAMLIT_THEME_"+mode+"_CHART_CATEGORICAL_COLORS"]), &chart); err != nil || !slices.Equal(chart, p.Chart) {
				t.Errorf("%s: env %s chart colors = %q (%v), want the palette's as a JSON array", th.Name, mode, got["STREAMLIT_THEME_"+mode+"_CHART_CATEGORICAL_COLORS"], err)
			}
		}
		for k, v := range map[string]string{
			"STREAMLIT_THEME_LIGHT_PRIMARY_COLOR":    th.Light.Accent,
			"STREAMLIT_THEME_LIGHT_BACKGROUND_COLOR": th.Light.Bg,
			"STREAMLIT_THEME_LIGHT_TEXT_COLOR":       th.Light.Text,
			"STREAMLIT_THEME_DARK_PRIMARY_COLOR":     th.Dark.Accent,
			"STREAMLIT_THEME_DARK_BACKGROUND_COLOR":  th.Dark.Bg,
			"STREAMLIT_THEME_DARK_TEXT_COLOR":        th.Dark.Text,
			"STREAMLIT_THEME_FONT":                   th.Fonts.Sans,
		} {
			if got[k] != v {
				t.Errorf("%s: env %s = %q, want %q", th.Name, k, got[k], v)
			}
		}
	}
}

func TestPlotlyTemplateUsesTheChartColors(t *testing.T) {
	t.Parallel()
	for _, th := range All() {
		for dark, p := range map[bool]Palette{false: th.Light, true: th.Dark} {
			var tpl struct {
				Layout struct {
					Colorway []string `json:"colorway"`
					Paper    string   `json:"paper_bgcolor"`
					Font     struct {
						Color  string `json:"color"`
						Family string `json:"family"`
					} `json:"font"`
				} `json:"layout"`
			}
			if err := json.Unmarshal([]byte(th.Plotly(dark)), &tpl); err != nil {
				t.Fatalf("%s dark=%v: %v", th.Name, dark, err)
			}
			if !slices.Equal(tpl.Layout.Colorway, p.Chart) || tpl.Layout.Paper != p.Surface || tpl.Layout.Font.Color != p.Text || tpl.Layout.Font.Family != th.Fonts.Sans {
				t.Errorf("%s dark=%v: template layout = %+v", th.Name, dark, tpl.Layout)
			}
		}
	}
}

// cssVars reads the custom properties of one rule's body.
func cssVars(body string) map[string]string {
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`(--[a-z0-9-]+):\s*([^;]+);`).FindAllStringSubmatch(body, -1) {
		out[m[1]] = strings.TrimSpace(m[2])
	}
	return out
}

// The default theme is the web UI's own look: each color of it is the
// color of the UI's token it stands for (ui/src/styles/theme.css), in both
// palettes. A change to either is a change to both.
func TestTheDefaultThemeIsTheUIsLook(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(repo, "ui/src/styles/theme.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	light, rest, ok := strings.Cut(css, "@media (prefers-color-scheme:dark)")
	if !ok {
		t.Fatal("theme.css has no dark media query")
	}
	_, dark, ok := strings.Cut(rest, `:root[data-theme="dark"]{`)
	if !ok {
		t.Fatal(`theme.css has no :root[data-theme="dark"] rule`)
	}
	dark, _, _ = strings.Cut(dark, "\n}")
	th, _ := Get(Default)
	for mode, c := range map[string]struct {
		p    Palette
		vars map[string]string
	}{"light": {th.Light, cssVars(light)}, "dark": {th.Dark, cssVars(dark)}} {
		for _, tok := range c.p.uiTokens() {
			if got := c.vars[tok.ui]; !strings.EqualFold(got, tok.value) {
				t.Errorf("%s: the theme has %s for %s, and theme.css has %q", mode, tok.value, tok.ui, got)
			}
		}
	}
}

// The web UI's rules for the themes other than the default
// (ui/src/styles/brand-themes.css) are what the themes generate.
func TestTheUIsThemeRulesAreCurrent(t *testing.T) {
	t.Parallel()
	got, err := os.ReadFile(filepath.Join(repo, UICSSFile))
	if err != nil {
		t.Fatalf("%v (run go generate ./internal/brandkit)", err)
	}
	if string(got) != UICSS() {
		t.Fatalf("%s is not what the themes generate (run go generate ./internal/brandkit)", UICSSFile)
	}
	css := UICSS()
	if strings.Contains(css, `[data-brand="`+Default+`"]`) {
		t.Errorf("the default theme needs no rule: theme.css is it")
	}
	for _, th := range All() {
		if th.Name == Default {
			continue
		}
		for _, sel := range []string{
			`:root[data-brand="` + th.Name + `"]{`,
			`:root[data-brand="` + th.Name + `"]:not([data-theme="light"]){`,
			`:root[data-brand="` + th.Name + `"][data-theme="dark"]{`,
		} {
			if !strings.Contains(css, sel) {
				t.Errorf("no rule %s", sel)
			}
		}
	}
}

// The static site sample carries the default theme inline (one page cannot
// load a second file): the block between its marks is theme.css.
func TestTheStaticSampleCarriesTheDefaultTheme(t *testing.T) {
	t.Parallel()
	for _, f := range InlineFiles {
		raw, err := os.ReadFile(filepath.Join(repo, f))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Inlined(string(raw))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if got != string(raw) {
			t.Errorf("%s does not carry the default theme (run go generate ./internal/brandkit)", f)
		}
	}
}

func TestInlinedReplacesTheBlockBetweenTheMarks(t *testing.T) {
	t.Parallel()
	th, _ := Get(Default)
	page := "<style>\n" + InlineStart + "\nold\n" + InlineEnd + "\nbody{margin:0}\n</style>"
	got, err := Inlined(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "old") || !strings.Contains(got, "--brand-bg: "+th.Light.Bg+";") || !strings.HasSuffix(got, "\nbody{margin:0}\n</style>") {
		t.Fatalf("Inlined = %q", got)
	}
	if again, _ := Inlined(got); again != got {
		t.Fatal("Inlined changes a page that is current")
	}
	if _, err := Inlined("<style></style>"); err == nil {
		t.Fatal("a page without the marks is not an error")
	}
}

func TestThemesAreChecked(t *testing.T) {
	t.Parallel()
	good, _ := Get(Default)
	for name, change := range map[string]func(*Theme){
		"a name that is not the file's": func(th *Theme) { th.Name = "other" },
		"a color that is not hex":       func(th *Theme) { th.Light.Accent = "red" },
		"a short hex color":             func(th *Theme) { th.Dark.Bg = "#fff" },
		"too few chart colors":          func(th *Theme) { th.Light.Chart = th.Light.Chart[:2] },
		"a font with a quote":           func(th *Theme) { th.Fonts.Sans = `"Inter", sans-serif` },
		"a font with a semicolon":       func(th *Theme) { th.Fonts.Mono = "x; background: url(y)" },
		"a radius that is not a length": func(th *Theme) { th.Radius = "big" },
		"no title":                      func(th *Theme) { th.Title = "" },
	} {
		th := good
		th.Light.Chart = slices.Clone(good.Light.Chart)
		change(&th)
		if err := th.check(Default); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := good.check(Default); err != nil {
		t.Fatalf("the default theme: %v", err)
	}
}
