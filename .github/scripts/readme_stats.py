"""Draw the README downloads chart: Docker pulls from GHCR (last 30 days) and binary downloads.

Reads public pages only, needs no token. Usage: python3 readme_stats.py OUT.svg
"""
import json
import re
import sys
import urllib.request

REPO = "stackshy/cloudemu"
PKG = f"https://github.com/{REPO}/pkgs/container/cloudemu"


def get(url):
    req = urllib.request.Request(url, headers={"User-Agent": "cloudemu-readme-stats"})
    with urllib.request.urlopen(req, timeout=30) as r:
        return r.read().decode()


def ghcr():
    page = get(PKG)
    total = int(re.search(r'Total downloads</span>\s*<h3 title="(\d+)"', page).group(1))
    days = re.findall(r'data-merge-count="(\d+)"\s+data-date="([\d-]+)"', page)
    days = sorted({d: int(c) for c, d in days}.items())
    return total, days


def binaries():
    rel = json.loads(get(f"https://api.github.com/repos/{REPO}/releases?per_page=100"))
    return sum(a["download_count"] for r in rel for a in r["assets"])


def svg(total, days, bins):
    w, h, top, bot, left, right = 620, 250, 104, 210, 24, 596
    peak = max(c for _, c in days) or 1
    step = (right - left) / len(days)
    bars = []
    for i, (d, c) in enumerate(days):
        bh = max(2, (bot - top) * c / peak)
        x = left + i * step + step * 0.18
        bars.append(f'<rect class="bar" x="{x:.1f}" y="{bot - bh:.1f}" width="{step * 0.64:.1f}" height="{bh:.1f}" rx="2">'
                    f'<title>{d}: {c} pulls</title></rect>')
    last30 = sum(c for _, c in days)
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}">
<title>cloudemu downloads: {total:,} Docker pulls in total, {last30:,} in the last 30 days, and {bins:,} binary downloads.</title>
<style>.ink{{fill:#131816}}.mut{{fill:#59636e}}.card{{fill:#fff;stroke:#d0d7de}}.bar{{fill:#ff6b35}}.ax{{stroke:#d0d7de}}
text{{font-family:-apple-system,"Segoe UI",Helvetica,Arial,sans-serif}}
@media (prefers-color-scheme:dark){{.ink{{fill:#e6edf3}}.mut{{fill:#9198a1}}.card{{fill:#0d1117;stroke:#3d444d}}.ax{{stroke:#3d444d}}}}</style>
<rect class="card" x="0.5" y="0.5" width="{w - 1}" height="{h - 1}" rx="12"/>
<text class="mut" x="{left}" y="34" font-size="13">Docker pulls</text>
<text class="ink" x="{left}" y="70" font-size="32" font-weight="700">{total:,}</text>
<text class="mut" x="220" y="34" font-size="13">Last 30 days</text>
<text class="ink" x="220" y="70" font-size="32" font-weight="700">{last30:,}</text>
<text class="mut" x="420" y="34" font-size="13">Binary downloads</text>
<text class="ink" x="420" y="70" font-size="32" font-weight="700">{bins:,}</text>
<line class="ax" x1="{left}" y1="{bot + 0.5}" x2="{right}" y2="{bot + 0.5}"/>
{"".join(bars)}
<text class="mut" x="{left}" y="232" font-size="12">{days[0][0]}</text>
<text class="mut" x="{right}" y="232" font-size="12" text-anchor="end">{days[-1][0]} · daily Docker pulls</text>
</svg>
'''


if __name__ == "__main__":
    t, d = ghcr()
    open(sys.argv[1], "w").write(svg(t, d, binaries()))
