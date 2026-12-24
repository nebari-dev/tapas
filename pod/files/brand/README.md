# Brand kit

The look of this platform, for the apps that run on it. Each folder under
`themes/` is one theme; `$JAVO_THEME` names the one this install uses, so
an app reads `/opt/javo/brand/themes/$JAVO_THEME/`:

- `theme.css`: the theme's colors and fonts as `--brand-*` custom
  properties, light and dark, and plain elements (body, headings, links,
  buttons, fields, tables) drawn in them. A web page includes it.
- `tokens.json`: the same values for code.
- `plotly-light.json` and `plotly-dark.json`: a Plotly template.
- `env`: settings a framework reads from its environment (Streamlit's
  theme). Apps started by the platform already have them.

`$JAVO_BRAND_NAME` is the install's name, and `$JAVO_BRAND_LOGO` its logo's
address when it has one.

Everything here is generated from the themes in `internal/brandkit` of the
platform's source: a change made here is lost.
