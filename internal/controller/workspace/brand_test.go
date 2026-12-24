package workspace

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/brandkit"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/model"
)

// brandPod is the pod of alice's streamlit app on an install with the look
// b, and its app container.
func brandPod(t *testing.T, b Brand, change func(*model.App)) corev1.Container {
	t.Helper()
	ws, tpl, _ := madeApp(t)
	ws.MadeBy = ""
	if change != nil {
		change(ws)
	}
	pod := madePod(t, Inputs{App: ws, Template: tpl, Images: testImages, Brand: b})
	return pod.Spec.Containers[0]
}

// An app is told the install's theme, name and logo, so what it draws
// looks like the platform it runs on.
func TestAnAppIsToldTheInstallsLook(t *testing.T) {
	t.Parallel()
	c := brandPod(t, Brand{Theme: "openteams", Name: "Acme Lab", Logo: "https://tapas.example.com/branding/logo-light", LogoDark: "https://cdn.example.com/dark.svg"}, nil)
	for name, want := range map[string]string{
		"JAVO_THEME":           "openteams",
		"JAVO_BRAND_NAME":      "Acme Lab",
		"JAVO_BRAND_LOGO":      "https://tapas.example.com/branding/logo-light",
		"JAVO_BRAND_LOGO_DARK": "https://cdn.example.com/dark.svg",
	} {
		if got, _ := envOf(c, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// An install without a logo sets no logo variable: an app then shows none,
// instead of a broken image.
func TestAnAppOfAnInstallWithoutALogoIsToldNone(t *testing.T) {
	t.Parallel()
	c := brandPod(t, Brand{Theme: brandkit.Default, Name: "PowerShift | Intelligence Hub"}, nil)
	if got, _ := envOf(c, "JAVO_THEME"); got != brandkit.Default {
		t.Errorf("JAVO_THEME = %q", got)
	}
	for _, name := range []string{"JAVO_BRAND_LOGO", "JAVO_BRAND_LOGO_DARK"} {
		if got, ok := envOf(c, name); ok {
			t.Errorf("%s = %q, want it unset", name, got)
		}
	}
}

// The look is the platform's to say: a variable of the same name written
// into the app's own variables does not replace it.
func TestAnAppCannotRenameTheInstallsLook(t *testing.T) {
	t.Parallel()
	c := brandPod(t, Brand{Theme: brandkit.Default, Name: "Acme Lab"}, func(a *model.App) {
		a.Env = []model.EnvVar{{Name: "JAVO_THEME", Value: "mine"}, {Name: "JAVO_BRAND_NAME", Value: "Mine"}}
	})
	if got, _ := envOf(c, "JAVO_THEME"); got != brandkit.Default {
		t.Errorf("JAVO_THEME = %q", got)
	}
	if got, _ := envOf(c, "JAVO_BRAND_NAME"); got != "Acme Lab" {
		t.Errorf("JAVO_BRAND_NAME = %q", got)
	}
}

// What the controller tells apps is the platform's branding config: a logo
// given as a URL is that URL, and one given as a file is where the gateway
// serves it, under the UI's public address.
func TestBrandOfReadsThePlatformsBranding(t *testing.T) {
	t.Parallel()
	var c config.BrandingCfg
	c.Name, c.Theme = "Acme Lab", "openteams"
	c.Logo.Light.File = "/etc/javo-branding/logo-light"
	c.Logo.Dark.URL = "https://cdn.example.com/dark.svg"
	got := BrandOf(c, "https://tapas.example.com")
	want := Brand{Theme: "openteams", Name: "Acme Lab", Logo: "https://tapas.example.com/branding/logo-light", LogoDark: "https://cdn.example.com/dark.svg"}
	if got != want {
		t.Fatalf("BrandOf = %+v, want %+v", got, want)
	}

	// Only a light logo: the dark scheme shows it too, as the UI does.
	c.Logo.Dark.URL = ""
	if got := BrandOf(c, "https://tapas.example.com"); got.LogoDark != got.Logo || got.Logo == "" {
		t.Fatalf("with only a light logo: %+v", got)
	}

	// A logo file with no public address to load it from is no logo.
	if got := BrandOf(c, ""); got.Logo != "" || got.LogoDark != "" {
		t.Fatalf("without a public address: %+v", got)
	}

	// Nothing configured: the default theme and no logo.
	if got := BrandOf(config.BrandingCfg{}, "https://tapas.example.com"); got != (Brand{Theme: brandkit.Default, Name: config.DefaultBrandName}) {
		t.Fatalf("with no branding: %+v", got)
	}
}
