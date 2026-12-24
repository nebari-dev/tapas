---
title: Branding
description: Your own product name, logo and favicon, and the theme of the UI and the apps.
sidebar:
  order: 11.5
---

An install can show its own name, logo, favicon and accent colour instead of Tapas's. Everyone sees them, the sign-in page too, and so do the pages shown at an app's address when it does not open (not found, refused, not answering), which carry `svg` and `base64` images in the page itself. They are display only: Kubernetes objects, labels, cookies and environment variables keep the name `javo`.

```yaml
branding:
  name: Acme Lab # sidebar, sign-in page and browser tab title
  theme: powershift # the look of the UI and of the apps made here
  accent: "#0a7d55" # #rrggbb or #rgb, used in both themes
  logo:
    light:
      svg: | # the SVG file's text
        <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 30">...</svg>
    dark:
      url: https://cdn.example.com/acme-logo-dark.svg # optional, for the dark theme
  favicon:
    base64: iVBORw0KGgoAAAANSUhEUgAA... # a PNG, base64
```

Each image takes one of:

- `url`: an https address the browser loads the image from. The UI allows images from that host and from no other.
- `svg`: the text of an SVG file. Pass a file with `helm upgrade ... --set-file branding.logo.light.svg=logo.svg`.
- `base64`: a PNG, JPEG, GIF, WebP or ICO file in base64, such as `base64 -w0 favicon.png`.

`svg` and `base64` images go into the ConfigMap `javo-branding`; the gateway serves them at `/branding/logo-light`, `/branding/logo-dark` and `/branding/favicon`. Each file may be at most 256 KiB, and its type is told by its bytes: the gateway does not start with a file that is not one of those images. An SVG is served with a Content-Security-Policy that stops it from running script or loading anything.

The logo is drawn 30 pixels high at the top left of the sidebar, and 56 pixels high, centered, on the sign-in page, where a wide logo is made smaller to fit the sign-in card. Without `dark`, the light logo shows in both themes. Leave a value empty to keep Tapas's own. The UI reads the branding from `GET /api/branding`, which needs no sign-in.

## Themes

`branding.theme` picks the look of the install from the themes the platform ships: `powershift`, the default, and `openteams`. Each has a light and a dark palette, fonts and a corner radius. A name that is not a theme stops the config from loading, with the names there are. The UI follows the theme, and so do the apps people and their coding agents make:

- Every app is told the theme as `JAVO_THEME`, the install's name as `JAVO_BRAND_NAME` and, when the install has a logo, its address as `JAVO_BRAND_LOGO` (and `JAVO_BRAND_LOGO_DARK`). An app cannot set these itself.
- Apps that run in the platform's environment have the brand kit at `/opt/javo/brand`: for each theme a stylesheet (`theme.css`), the same values as JSON (`tokens.json`) and a Plotly template. `README.md` there says what each file is.
- A Streamlit app starts in the theme, its charts included, with no change to its code. One with a `[theme]` of its own in `.streamlit/config.toml`, in the folder it starts in or in the home, keeps that.
- The sample apps for the static site, custom and Dash templates are drawn in the theme, and the guide coding agents read tells them to use the kit for what they build.

A running app keeps the look it started with: after changing `branding.theme`, an app follows at its next start. A page that copied `theme.css` into itself, as a single-file static site must, keeps the copy until it is made again.

The themes are part of the platform, not of the config: an install picks one and sets its name and logo, and does not define colors of its own beyond `accent`.
