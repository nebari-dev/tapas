package workspace

import (
	"strings"

	"github.com/nebari-dev/javo/internal/brandkit"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/workload"
)

// The variables that tell an app the install's look. The brand kit in the
// pod files has each theme's files under brand/themes/<JAVO_THEME>
// (internal/brandkit), and pod-user.sh reads the theme's settings from
// there.
const (
	envTheme         = "JAVO_THEME"
	envBrandName     = "JAVO_BRAND_NAME"
	envBrandLogo     = "JAVO_BRAND_LOGO"
	envBrandLogoDark = "JAVO_BRAND_LOGO_DARK"
)

// Brand is the install's look as an app is told it.
type Brand struct {
	// Theme is the install's theme (branding.theme): JAVO_THEME.
	Theme string
	// Name is the install's name (branding.name): JAVO_BRAND_NAME.
	Name string
	// Logo and LogoDark are the addresses of the install's logo for the
	// light and the dark scheme (JAVO_BRAND_LOGO, JAVO_BRAND_LOGO_DARK);
	// empty when the install has none, and the variable is then left out.
	Logo, LogoDark string
}

// BrandOf is the look apps are told of on an install with the branding c,
// whose UI is at uiURL (empty when the install sets no public address). A
// logo given as a URL is that URL; one given as a file is where the gateway
// serves it, without a sign-in, and so needs uiURL. Without a dark logo the
// light one is the dark scheme's too, as in the UI.
func BrandOf(c config.BrandingCfg, uiURL string) Brand {
	b := Brand{Theme: c.Theme, Name: c.Name}
	if b.Theme == "" {
		b.Theme = brandkit.Default
	}
	if b.Name == "" {
		b.Name = config.DefaultBrandName
	}
	address := func(img config.BrandImage, name string) string {
		switch {
		case img.URL != "":
			return img.URL
		case img.File != "" && uiURL != "":
			return strings.TrimRight(uiURL, "/") + config.BrandImagesPath + name
		}
		return ""
	}
	b.Logo = address(c.Logo.Light, config.BrandLogoLight)
	if b.LogoDark = address(c.Logo.Dark, config.BrandLogoDark); b.LogoDark == "" {
		b.LogoDark = b.Logo
	}
	return b
}

// addBrand tells the main unit the install's look. The names are the
// platform's (model.ProductEnvPrefix), so an app's own variables do not
// replace them.
func addBrand(s *workload.Spec, b Brand) {
	for _, e := range []workload.Env{
		{Name: envTheme, Value: b.Theme},
		{Name: envBrandName, Value: b.Name},
		{Name: envBrandLogo, Value: b.Logo},
		{Name: envBrandLogoDark, Value: b.LogoDark},
	} {
		if e.Value != "" {
			s.Main.SetEnv(e)
		}
	}
}
