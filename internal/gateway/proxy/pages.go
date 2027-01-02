package proxy

import (
	"html/template"
	"net/http"
	"regexp"
	"strings"

	"github.com/nebari-dev/javo/internal/gateway/branding"
	"github.com/nebari-dev/javo/internal/reasons"
)

// page is one of the proxy's pages: its copy, and the button that leads on.
// Refresh, when set, is the seconds after which the page loads its address
// again. Start, when set, is where a Start button, in place of the link,
// posts a form with StartTo in it (see proxy.pressStart).
type page struct {
	reasons.Page
	Link, LinkText string
	Refresh        string
	Start, StartTo string
}

// pages writes the pages the proxy shows a browser in place of an app, as
// the web UI looks: the install's name, mark and accent, the UI's fonts,
// colours and sizes, light and dark. ui is the address of a web UI page
// (nil: the path alone, for pages on the UI's host).
type pages struct {
	brand branding.BrandingView
	csp   string
	ui    func(path string) string
}

func newPages(b *branding.Branding, ui func(path string) string) pages {
	if b == nil {
		b = branding.Default()
	}
	if ui == nil {
		ui = func(path string) string { return path }
	}
	img := append([]string{"'self'", "data:"}, b.ImageOrigins()...)
	csp := "default-src 'none'; style-src 'unsafe-inline'; img-src " + strings.Join(img, " ") +
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	return pages{brand: b.Embedded(), csp: csp, ui: ui}
}

// show writes code's page with the button to the person's apps. A platform
// admin also gets the page's admin line, if it has one.
func (ps pages) show(w http.ResponseWriter, status int, code reasons.MessageCode, platformAdmin bool) {
	p := page{Page: reasons.PageFor(code), Link: "/apps", LinkText: "See your apps"}
	if !platformAdmin {
		p.Admin, p.AdminDoc = "", ""
	}
	ps.write(w, status, p)
}

func (ps pages) notFound(w http.ResponseWriter) {
	ps.show(w, http.StatusNotFound, reasons.MsgAppNotFound, false)
}

// pageData is what pageTmpl is run with. The image addresses come from the
// branding config (https URLs) or are data: URLs of checked images, and the
// accent is a checked hex colour, so they are marked safe.
type pageData struct {
	page
	Name, FullName               string
	LogoLight, LogoDark, Favicon template.URL
	Accent                       template.CSS
}

var hexColour = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

func (ps pages) write(w http.ResponseWriter, status int, p page) {
	if p.Link != "" {
		p.Link = ps.ui(p.Link)
	}
	csp := ps.csp
	if p.Start != "" {
		csp = strings.Replace(csp, "form-action 'none'", "form-action 'self'", 1)
	}
	v := pageData{page: p, FullName: ps.brand.Name, Name: shortName(ps.brand.Name),
		LogoLight: template.URL(ps.brand.LogoLight), LogoDark: template.URL(ps.brand.LogoDark), Favicon: template.URL(ps.brand.Favicon)}
	if hexColour.MatchString(ps.brand.Accent) {
		v.Accent = template.CSS(ps.brand.Accent)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, v)
}

// shortName is the name where there is room for one word, as the UI's
// sidebar shows it: "PowerShift | Intelligence Hub" is "PowerShift".
func shortName(name string) string {
	if s := strings.TrimSpace(strings.SplitN(name, " | ", 2)[0]); s != "" {
		return s
	}
	return name
}

// pageTmpl is the web UI's look in one page: ui/src/styles/theme.css's
// tokens, the page heading (24px on 32px, Inter Tight Medium), a card as
// on the not-found page (ui/src/app/NotFound.tsx) and a primary button
// (36px). It loads nothing but the brand's images: the UI's font files are
// on the UI's host, so the fonts are named for a browser that has them and
// fall back to the system's.
var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · {{.Name}}</title>
{{with .Refresh}}<meta http-equiv="refresh" content="{{.}}">
{{end}}{{if .Favicon}}<link rel="icon" href="{{.Favicon}}">{{else}}<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="icon" href="/favicon.ico" sizes="32x32">
<link rel="icon" href="/favicon.png" type="image/png" sizes="180x180">
<link rel="apple-touch-icon" href="/favicon.png">{{end}}
<style>
:root{--font-sans:'Inter',-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;--font-display:'Inter Tight','Inter',-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;
--bg:#f7f8fc;--wash:radial-gradient(ellipse 70% 55% at 50% 30%,#eef2fd,transparent 70%);--surface:#ffffff;--border:#e4e4e7;
--text:#262628;--text-body:#3f3f46;--text-2:#55555e;--accent:#022791;--accent-text:#022791;--on-ink:#ffffff;--hover-ink:rgba(0,0,0,.22);
--shadow:0 1px 2px rgba(0,0,0,.04);--mark:#022791;--mark-2:#4d75fe}
@media (prefers-color-scheme:dark){:root{--bg:#080c18;--wash:radial-gradient(ellipse 70% 55% at 50% 30%,#101a36,transparent 70%);--surface:#111829;--border:#283350;
--text:#edf1ff;--text-body:#c5cce0;--text-2:#9aa3bf;--accent:#4569e5;--accent-text:#9db3ff;--hover-ink:rgba(255,255,255,.08);
--shadow:0 1px 2px rgba(0,0,0,.3);--mark:#ffffff}}
{{with .Accent}}:root{--accent:{{.}};--accent-text:color-mix(in srgb,{{.}} 80%,var(--text))}{{end}}
*{box-sizing:border-box}
html,body{margin:0;padding:0}
body{min-height:100vh;background:var(--wash) fixed,var(--bg);color:var(--text);font-family:var(--font-sans);font-size:14px;line-height:22px;-webkit-font-smoothing:antialiased}
main{max-width:560px;margin:0 auto;padding:14vh 16px 64px}
.brand{display:flex;align-items:center;gap:8px;margin-bottom:40px;font-size:14px;font-weight:500;color:var(--text)}
.mark{width:24px;height:20px;flex:none}.m1{fill:var(--mark)}.m2{fill:var(--mark-2)}
.logo{height:28px;width:auto;max-width:160px;object-fit:contain;object-position:left center}
.logo.dark{display:none}
@media (prefers-color-scheme:dark){.logo.light{display:none}.logo.dark{display:block}}
h1{font-family:var(--font-display);font-weight:500;font-size:24px;line-height:32px;letter-spacing:0;color:var(--text);margin:0 0 6px}
.card{margin-top:36px;padding:22px;background:var(--surface);border:1px solid var(--border);border-radius:12px;box-shadow:var(--shadow)}
.card p{margin:0 0 14px;color:var(--text-body)}
.card p.admin{color:var(--text-2)}
.card>:last-child{margin-bottom:0}
a{color:var(--accent-text);text-decoration:none}
a:hover{text-decoration:underline}
.btn{display:inline-flex;align-items:center;justify-content:center;height:36px;min-width:64px;padding:0 12px;border-radius:8px;border:1px solid var(--accent);background:var(--accent);color:var(--on-ink);font-weight:500;font-size:13px;line-height:20px;white-space:nowrap;text-decoration:none}
button.btn{font-family:inherit;cursor:pointer}
.btn:hover{text-decoration:none;background-image:linear-gradient(var(--hover-ink),var(--hover-ink))}
:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
</style></head>
<body><main>
<div class="brand">{{if .LogoLight}}<img class="logo{{if .LogoDark}} light{{end}}" src="{{.LogoLight}}" alt="{{.FullName}}">{{with .LogoDark}}<img class="logo dark" src="{{.}}" alt="{{$.FullName}}">{{end}}{{else}}<svg class="mark" viewBox="0 0 55.61 64" aria-hidden="true"><path class="m1" d="M13.4037 58.3353L21.5458 35.3802L10.5541 35.2906C9.27575 35.2803 8.03876 34.4464 7.50468 33.7607C6.79143 32.8476 6.2987 30.8733 7.04296 29.6053L24.4471 0.0826929L0.00688757 0V0.754599L0 0.730482V64H11.736C11.6533 63.3419 13.159 59.0244 13.4037 58.3353Z"/><path class="m2" d="M33.964 0.365241L27.1244 20.426L37.9782 20.6465C39.4806 20.6775 40.7348 21.6113 41.2792 22.5003C42.0614 23.7683 42.0786 25.2499 41.2895 26.5972L26.9348 51.0236L31.3867 50.9926C37.675 50.6618 43.4465 47.9397 47.9259 43.6326C51.282 40.404 53.4183 36.4794 54.7863 32.093C55.3582 30.2565 55.503 28.7783 55.5822 26.8969C56.137 13.7551 46.7923 2.22246 33.964 0.368685V0.365241Z"/></svg><span>{{.Name}}</span>{{end}}</div>
<h1>{{.Title}}</h1>
<div class="card">
<p>{{.What}}</p>
<p>{{.Todo}}</p>
{{with .Admin}}<p class="admin">{{.}} <a href="{{$.AdminDoc}}">How to give apps their own addresses</a></p>
{{end}}{{if .Start}}<form method="post" action="{{.Start}}"><input type="hidden" name="to" value="{{.StartTo}}"><button class="btn primary" type="submit">Start</button></form>
{{else if .Link}}<div class="bar"><a class="btn primary" href="{{.Link}}">{{.LinkText}}</a></div>
{{end}}</div>
</main></body></html>`))
