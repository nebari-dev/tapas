# Template logos

`src/components/KindLogo.tsx` maps each WorkspaceTemplate kind to an SVG vendored under `src/assets/logos/`.
Nothing is fetched at runtime. Files are copied verbatim unless noted. One-colour marks are drawn in the
brand colour listed (via CSS mask); the others keep their own colours. Copyright notices and license
texts for the logos that need them are in [src/assets/logos/NOTICES.md](src/assets/logos/NOTICES.md).

Simple Icons files come from npm `simple-icons@16.35.0` (CC0 1.0), tarball
`https://registry.npmjs.org/simple-icons/-/simple-icons-16.35.0.tgz`,
integrity `sha512-TCfl/2+GTrx0nCo4pEWGvxhOb8c6NsqOU1OpwjtF4lwJAthB8IYVD0fuIMjLMg6JFuG1YBO0t1iETQqJLqkoJA==`, path `icons/<slug>.svg`.
Simple Icons has no mark for Panel, Bokeh, Voila, marimo or Pluto.jl; its `dash` icon is the
Dash cryptocurrency, not Plotly Dash; it has no Visual Studio Code icon.

| Kind | File | Source | License | Colour |
|---|---|---|---|---|
| jupyterlab | jupyter.svg | Simple Icons `jupyter` | CC0 1.0 | #f37626 |
| streamlit | streamlit.svg | Simple Icons `streamlit` | CC0 1.0 | #ff4b4b |
| fastapi | fastapi.svg | Simple Icons `fastapi` | CC0 1.0 | #009688 |
| dash | plotly.svg | Simple Icons `plotly` (plotly/dash ships no SVG logo of its own) | CC0 1.0 | #7a76ff |
| gradio | gradio.svg | Simple Icons `gradio` | CC0 1.0 | #f97316 |
| rstudio | rstudioide.svg | Simple Icons `rstudioide` (RStudio IDE) | CC0 1.0 | #75aadb |
| git (source choice, not a kind) | git.svg | Simple Icons `git` | CC0 1.0 | #f03c2e |
| python | python.svg | Simple Icons `python` | CC0 1.0 | #3776ab |
| julia | julia.svg | Simple Icons `julia` | CC0 1.0 | #9558b2 |
| r | r.svg | Simple Icons `r` | CC0 1.0 | #276dc3 |
| go | go.svg | Simple Icons `go` | CC0 1.0 | #00add8 |
| node | nodedotjs.svg | Simple Icons `nodedotjs` | CC0 1.0 | #5fa04e |
| panel | panel.svg | https://github.com/holoviz/panel/blob/0cdecfd06cb15c88396c4440427acbada8729d0b/doc/_static/icons/icon-vector.svg | BSD-3-Clause | own |
| bokeh | bokeh.svg | https://github.com/bokeh/bokeh/blob/4176d3f2f650f98f053c363b0cd404991223b846/bokehjs/test/assets/images/logo.svg | BSD-3-Clause | own |
| voila | voila.svg | https://github.com/voila-dashboards/voila/blob/2993413ffb950476ff7b44abf84fe56f656e7772/packages/jupyterlab-preview/style/voila.svg | BSD-3-Clause | own (1) |
| marimo | marimo.svg | https://github.com/marimo-team/marimo-lsp/blob/72c00ce7e9bd4823e52552e266957f41c0b49c1b/extension/icons/marimo-icon-light.svg | Apache-2.0 | #1c7361 light (from marimo's logotype), #cccccc dark (from marimo-icon-dark.svg) |
| pluto | pluto.svg | https://github.com/JuliaPluto/Pluto.jl/blob/1d86801cc30629a38ed9775c27e3c7b2acd58fca/frontend/img/favicon.svg (tag v1.1.0) | MIT | own |
| claude-code | claudecode.svg | Simple Icons `claudecode` (Claude Code) | CC0 1.0 | #d97757 |
| pi | pi.svg | pi's own mark, transcribed (2) from https://github.com/earendil-works/pi/blob/71023aec1546d6d677a65669c5665c0927ce0dd0/packages/coding-agent/src/modes/interactive/components/pi-logo.ts | MIT | own |
| herdr | herdr.svg | https://github.com/herdrdev/herdr/blob/2ecf19a92fc3a7fff75b6ce3655ef04f4625ec01/assets/logo.svg (tag v0.9.5) | Apache-2.0 | text colour (3) |
| harf | harf.svg | https://github.com/aktech/harf/blob/c4aca4bd703ed2aa51839c9c0c45cfb70fd3f8f0/web/brand/harf-mark-ink.svg | Apache-2.0 | own (5) |
| vscode | vscode.png | https://github.com/nebari-dev/jhub-apps/blob/ff5faa9ef2bb9171e7fd650446bbd368a43a22fa/jhub_apps/static/img/logos/vscode.png | BSD-3-Clause | text colour (4) |
| whybook | whybook.svg | Whybook's own icon (the `svgstr` of `epiIcon`, copied verbatim) from https://github.com/openteams-ai/whybook/blob/9c486c5cda9f52679253e347bead3c07950fbb61/src/icons.ts (tag v0.5.1) | Apache-2.0 | own |
| custom | none | Lucide `square-terminal` (not a product) | ISC | text colour |

## Connector logos

`ConnectorLogo` in `src/components/KindLogo.tsx` maps each connector catalogue id (internal/connectors/catalog) to a logo.
The full-colour files are copied verbatim from gilbarbara/logos (CC0 1.0) at commit
`875d71c5a8e4aa90a33f8b3ea15b8945de9cc183`. It has only HubSpot's wordmark, so HubSpot's sprocket comes from
Simple Icons as above; it has no Greenhouse mark, so Greenhouse's comes from Simple Icons too. Neither gilbarbara/logos nor
Simple Icons has Apollo.io's mark (Simple Icons' `apollographql` is Apollo GraphQL, another company), so it comes
from Apollo.io itself. A custom connector gets the Lucide `plug` icon.

| Catalogue id | File | Source | License | Colour |
|---|---|---|---|---|
| slack | slack.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/slack-icon.svg | CC0 1.0 | own |
| github | github.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/github-icon.svg | CC0 1.0 | text colour (one-colour mark) |
| notion | notion.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/notion-icon.svg | CC0 1.0 | own |
| hubspot | hubspot.svg | Simple Icons `hubspot` | CC0 1.0 | #ff7a59 |
| google-gmail | gmail.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/google-gmail.svg | CC0 1.0 | own |
| google-calendar | googlecalendar.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/google-calendar.svg | CC0 1.0 | own |
| google-drive | googledrive.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/google-drive.svg | CC0 1.0 | own |
| greenhouse | greenhouse.svg | Simple Icons `greenhouse` (its data names Greenhouse's brand portal, https://brand.greenhouse.io/brand-portal/p/6, as the source) | CC0 1.0 | #24a47f |
| apollo | apollo.svg | Apollo.io's own icon (6), https://www.apollo.io/icon.svg, fetched 2026-12-09, SHA-256 `a879057d70f90d0620da34b98a85c1de587b3eaa2c025e78cef5932cba3727ca` | Apollo.io trademark, no open license (6) | own |

## Model provider logos

`ModelLogo` in `src/components/ModelLogo.tsx` reads a model's provider from its id, the prefix before the name
(`anthropic/claude-opus-5.5`) or the name itself where there is none (`claude-opus-5-5`), and draws that provider's
mark before the model wherever one is listed: the chat's model chip and menu, Admin > Models and Settings > Model. A
provider not in the table gets the Lucide `cpu` icon. All files are copied verbatim, from Simple Icons as above or
from gilbarbara/logos (CC0 1.0) at the commit the connector logos use. Simple Icons has no OpenAI or xAI mark.

Each mark is one color. It is drawn in its brand color where that color has a contrast of at least 3:1 on both
the lightest surface and the dark composer menu (`ModelLogo.test.tsx` checks), and in the text color otherwise.

| Provider | Id prefixes | File | Source | License | Color |
|---|---|---|---|---|---|
| Anthropic | anthropic | anthropic.svg | Simple Icons `anthropic` | CC0 1.0 | text color (brand #191919) |
| OpenAI | openai | openai.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/openai-icon.svg | CC0 1.0 | text color |
| Google | google | googlegemini.svg | Simple Icons `googlegemini` (Google Gemini) | CC0 1.0 | #8e75b2 |
| Moonshot AI | moonshotai, moonshot | moonshotai.svg | Simple Icons `moonshotai` | CC0 1.0 | text color (brand #000000) |
| xAI | x-ai, xai | grok.svg | https://github.com/gilbarbara/logos/blob/875d71c5a8e4aa90a33f8b3ea15b8945de9cc183/logos/grok-icon.svg (Grok) | CC0 1.0 | text color |
| DeepSeek | deepseek, deepseek-ai | deepseek.svg | Simple Icons `deepseek` | CC0 1.0 | #5786fe |
| Mistral AI | mistralai, mistral | mistralai.svg | Simple Icons `mistralai` | CC0 1.0 | #fa520f |
| Meta | meta, meta-llama, meta-models | meta.svg | Simple Icons `meta` | CC0 1.0 | text color (brand #0467df is too dark on the dark menu) |
| Qwen | qwen, alibaba | qwen.svg | Simple Icons `qwen` | CC0 1.0 | text color (brand #6950ef is too dark on the dark menu) |
| MiniMax | minimax, minimaxai | minimax.svg | Simple Icons `minimax` | CC0 1.0 | #e73562 |
| any other | | none | Lucide `cpu` (not a product) | ISC | text color |

(1) The Voila icon colours its two paths through JupyterLab theme classes that do not apply outside JupyterLab.
The vendored copy drops the `<style>` block and writes the light-theme colours (#268380, #f8e14b) as `fill`
attributes; the paths are unchanged.

(2) pi ships no logo file. Its mark is defined in code (`pi-logo.ts`, tag v1.3.0) as a 4 by 4 grid of square
pixels drawn with half blocks in the terminal: coral rgb(228,138,122), blue rgb(79,142,179) and yellow
rgb(234,182,93). `pi.svg` draws the same grid and colours as rectangles; nothing else is added.

(3) herdr's logo is a dark mark (#303438) on a light grey square. The vendored copy drops the square (one
`<rect>` line) so the mark can be drawn in the text colour in light and dark mode; the path is unchanged.

(4) The vscode kind uses the VS Code logo from jhub-apps, the app launcher Nebari used before. The source is
an 858 by 390 banner with a black mark on a light grey gradient. The vendored copy is cropped to a 243 by 243
square around the mark, and each pixel's darkness becomes its opacity, so the background is transparent and
the mark can be drawn in the text colour in light and dark mode. The shape is unchanged.

(5) Harf ships its mark in two colourings, `harf-mark-ink.svg` (a light letter on a dark square) and
`harf-mark-paper.svg` (the reverse). The ink one is copied verbatim and drawn in its own colours in light
and dark mode.

(6) Apollo.io's icon is the file its website names as its icon and its official MCP server's registry entry
(https://github.com/apolloio/apollo-mcp-plugin/blob/e4fcd6fe211a20ad40f88e3778b5cd1db17b45e6/server.json) names
as the server's icon. It is a 256 by 256 PNG wrapped in an SVG, copied verbatim. Apollo.io publishes no
license for it and no brand kit; it is a trademark of Apollo.io, shown only to name the service.

## The product's mark

`BrandMark` in `src/components/BrandMark.tsx` draws the PowerShift "P" where an install has no logo of its own: the
sidebar, the sign-in page and a new chat. It is OpenTeams' own mark, not a third-party file.

| File | Source | Use |
|---|---|---|
| src/assets/brand/mark-light.svg | PowerShift design file, `powershift-logo` component, light mark, exported 2026-12-19 and copied verbatim | two-color mark, on light grounds |
| src/assets/brand/mark-dark.svg | The same component, dark mark, exported 2026-12-19 and copied verbatim | white mark, on dark grounds |
| public/favicon.svg | Both marks' paths in a 64px square, the light one shown unless the browser's color scheme is dark | browser tab |
| public/favicon.png, public/favicon.ico | The light mark drawn at 180px and 32px on a clear ground | fallbacks, and the home-screen icon |

The brushed ring (`src/assets/brand/ring*.webp`, `RingMark.tsx`) and the animated Hub mark (`HubMark.tsx`) were the
marks before it. They are kept but no longer drawn.

## The waveform ring

`WaveMark` in `src/components/WaveMark.tsx` draws the ring round today on Home and the agent's mark in the chat. It is
OpenTeams' own drawing. `src/assets/home/wave-outer.svg` and `wave-inner.svg` are the two layers of the PowerShift
design file's `Waveform ring` component (light), exported 2026-12-19 and copied verbatim. Their color is set by the
theme in CSS.
