package config

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/brandkit"
)

// DefaultBrandName is the product name the UI shows when branding.name is
// unset. It is display text only: object names, labels, cookies and env vars
// keep model.ProductName.
const DefaultBrandName = "PowerShift | Intelligence Hub"

// MaxBrandNameRunes caps branding.name, so it fits the sidebar and a tab title.
const MaxBrandNameRunes = 64

// The gateway serves each image given as a file at BrandImagesPath plus its
// name, signed in or not. The controller tells apps the logo's address
// there.
const (
	BrandImagesPath = "/branding/"
	BrandLogoLight  = "logo-light"
	BrandLogoDark   = "logo-dark"
	BrandFavicon    = "favicon"
)

// BrandingCfg is the install's white-label look, shown to everyone,
// signed in or not.
type BrandingCfg struct {
	// Name is shown in the sidebar, the sign-in page and the page title.
	Name string `json:"name,omitempty"`
	// Theme is the look of the web UI and of the apps made here: one of the
	// themes the platform ships (internal/brandkit). Empty is
	// brandkit.Default.
	Theme string `json:"theme,omitempty"`
	// Accent is a #rgb or #rrggbb colour for the accent of both themes;
	// empty keeps the built-in accents.
	Accent string `json:"accent,omitempty"`
	// Logo is the mark at the top left of the sidebar and on the sign-in
	// page; unset keeps the Tapas mark.
	Logo struct {
		Light BrandImage `json:"light"`
		// Dark is used in the dark theme; unset uses Light there too.
		Dark BrandImage `json:"dark"`
	} `json:"logo"`
	// Favicon is the browser tab's icon; unset keeps the Tapas icon.
	Favicon BrandImage `json:"favicon"`
}

// BrandImage is one image: an https URL the browser loads, or a file the
// gateway serves (the chart mounts it from a ConfigMap). At most one is set.
type BrandImage struct {
	URL  string `json:"url,omitempty"`
	File string `json:"file,omitempty"`
}

// Set reports whether the image is configured.
func (i BrandImage) Set() bool { return i.URL != "" || i.File != "" }

var hexColour = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

func (c *BrandingCfg) applyDefaults() {
	setStr(&c.Name, DefaultBrandName)
	setStr(&c.Theme, brandkit.Default)
}

func (c BrandingCfg) validate(bad func(key, format string, a ...any)) {
	if n := utf8.RuneCountInString(c.Name); n > MaxBrandNameRunes {
		bad("branding.name", "%d characters is over %d", n, MaxBrandNameRunes)
	}
	for _, r := range c.Name {
		if unicode.IsControl(r) {
			bad("branding.name", "must not hold control characters such as a new line")
			break
		}
	}
	if !brandkit.Known(c.Theme) {
		bad("branding.theme", "%q is not a theme: pick one of %s", c.Theme, strings.Join(brandkit.Names(), ", "))
	}
	if c.Accent != "" && !hexColour.MatchString(c.Accent) {
		bad("branding.accent", "%q is not a #rgb or #rrggbb colour", c.Accent)
	}
	c.Logo.Light.validate("branding.logo.light", bad)
	c.Logo.Dark.validate("branding.logo.dark", bad)
	c.Favicon.validate("branding.favicon", bad)
	if c.Logo.Dark.Set() && !c.Logo.Light.Set() {
		bad("branding.logo.dark", "needs branding.logo.light: the light theme would show the Tapas mark")
	}
}

// hostPort is a host name or IPv4 address with an optional port: letters,
// digits, dots and hyphens only.
var hostPort = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)

// ValidHost is true when host is a plain host[:port]. Anything else (a ';',
// a space, a quote) could add a directive where the host is written into a
// Content-Security-Policy.
func ValidHost(host string) bool { return hostPort.MatchString(host) }

func (i BrandImage) validate(key string, bad func(key, format string, a ...any)) {
	if i.URL != "" && i.File != "" {
		bad(key, "set url or file, not both")
		return
	}
	if i.URL != "" {
		u, err := url.Parse(i.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || !ValidHost(u.Host) {
			bad(key+".url", "must be an https address with a plain host name and no user name or password")
		}
	}
	if i.File != "" && !filepath.IsAbs(i.File) {
		bad(key+".file", "%q is not an absolute path", i.File)
	}
}
