"""A Dash app: a scatter of the iris dataset bundled with plotly, filtered by a dropdown."""
import json
import os

import plotly.express as px
import plotly.graph_objects as go
import plotly.io as pio
from dash import Dash, Input, Output, dcc, html

# The platform's theme: Tapas names it in JAVO_THEME and has its colors
# and fonts (tokens.json) and a Plotly template of them in every app's pod.
# Outside Tapas the page and the chart keep Dash's and Plotly's own look.
page = {}
try:
    brand = os.path.join(os.environ.get("JAVO_FILES_DIR", "/opt/javo"), "brand", "themes", os.environ.get("JAVO_THEME", ""))
    with open(os.path.join(brand, "plotly-light.json"), encoding="utf-8") as f:
        pio.templates["brand"] = go.layout.Template(json.load(f))
    pio.templates.default = "plotly_white+brand"
    with open(os.path.join(brand, "tokens.json"), encoding="utf-8") as f:
        tokens = json.load(f)
    page = {
        "minHeight": "100vh",
        "margin": "-8px",
        "padding": "32px 40px",
        "background": tokens["light"]["bg"],
        "color": tokens["light"]["text"],
        "fontFamily": tokens["fonts"]["sans"],
    }
except OSError:
    pass

iris = px.data.iris()
species = sorted(iris["species"].unique())

app = Dash(__name__, title="Iris explorer")
app.layout = html.Div(
    [
        html.H1("Iris explorer"),
        dcc.Dropdown(species, species, multi=True, id="species"),
        dcc.Graph(id="scatter"),
    ],
    style=page,
)


@app.callback(Output("scatter", "figure"), Input("species", "value"))
def scatter(chosen):
    rows = iris[iris["species"].isin(chosen or [])]
    return px.scatter(rows, x="sepal_width", y="sepal_length", color="species")


if __name__ == "__main__":
    # Address, port and URL prefix come from HOST, PORT and
    # DASH_URL_BASE_PATHNAME, set by the template.
    app.run()
