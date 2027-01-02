"""Check the exact static directory handed to GitHub Pages, offline."""
import json
import re
import struct
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import unquote, urljoin, urlsplit
from xml.etree import ElementTree

ROOT = Path(__file__).resolve().parent / "public"
HOME = "https://lu-zhengda.github.io/updater/"
REPO = "https://github.com/lu-zhengda/updater"
LATEST = REPO + "/releases/latest"


def require(condition, message):
    if not condition:
        raise SystemExit(message)


class Page(HTMLParser):
    def __init__(self):
        super().__init__()
        self.tags = []
        self.in_head = False
        self.text = {}
        self.capture = None

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag in ("head", "body"):
            self.in_head = tag == "head"
        if tag == "meta" and attrs.get("name") == "msvalidate.01":
            require(self.in_head, "Bing verification must be in <head>")
        if tag == "meta" and attrs.get("name") == "google-site-verification":
            require(self.in_head, "Google verification must be in <head>")
        self.tags.append((tag, attrs))
        if tag == "title" or (tag == "script" and attrs.get("type") == "application/ld+json"):
            self.capture = tag

    def handle_data(self, data):
        if self.capture:
            self.text[self.capture] = self.text.get(self.capture, "") + data

    def handle_endtag(self, tag):
        if tag == "head":
            self.in_head = False
        if tag == self.capture:
            self.capture = None

    def value(self, tag, key, name, attr):
        values = [a.get(attr, "") for t, a in self.tags if t == tag and a.get(key) == name]
        require(len(values) == 1 and values[0].strip(), f"Expected one {name} with {attr}")
        return values[0]


def check_link(ref, base=HOME):
    require(ref and ref.strip(), "Empty URL")
    url = urlsplit(urljoin(base, ref))
    require(url.scheme == "https" and url.netloc, f"Invalid URL: {ref}")
    if url.netloc != urlsplit(HOME).netloc:
        return
    path = unquote(url.path)
    prefix = urlsplit(HOME).path
    require(path.startswith(prefix), f"Outside project: {ref}")
    target = ROOT / path[len(prefix):]
    if path.endswith("/"):
        target /= "index.html"
    require(ROOT in target.resolve().parents and target.is_file(), f"Missing file: {ref}")
    if url.fragment:
        page = Page()
        page.feed(target.read_text())
        require(any(a.get("id") == unquote(url.fragment) for _, a in page.tags),
                f"Missing anchor: {ref}")


for file in ROOT.rglob("*"):
    require(not file.is_symlink(), f"Unexpected symlink: {file}")
    base = urljoin(HOME, file.relative_to(ROOT).as_posix())
    if file.suffix == ".css":
        for ref in re.findall(r"""url\(\s*['"]?([^'")]+)['"]?\s*\)""", file.read_text()):
            check_link(ref, base)
    if file.suffix == ".html":
        page = Page()
        page.feed(file.read_text())
        for tag, attrs in page.tags:
            for key in ("href", "src"):
                if key in attrs:
                    check_link(attrs[key], base)
            if "srcset" in attrs:
                for candidate in attrs["srcset"].split(","):
                    check_link(candidate.strip().split(" ")[0], base)
            if tag == "meta" and attrs.get("name", "").lower() == "robots":
                directives = re.split(r"[,\s]+", attrs.get("content", "").lower())
                require(not {"none", "noindex"}.intersection(directives), "Indexing blocked")
            if tag == "img":
                require(attrs.get("src") and "alt" in attrs, "Image needs src and alt")

page = Page()
html = (ROOT / "index.html").read_text()
page.feed(html)
links = {a.get("href") for tag, a in page.tags if tag == "a"}
for template in ("feedback", "bug", "feature"):
    require(f"{REPO}/issues/new?template={template}.md" in links, f"Missing {template} link")
require(page.text.get("title", "").strip(), "Missing title")
require(page.value("meta", "name", "msvalidate.01", "content") == "35E64F329BCFF538F6612297A442FCBF",
        "Wrong Bing verification code")
require(page.value("meta", "name", "google-site-verification", "content") == "IBqdV9aHddkKjitGYIK5drm7v_cNhh1giMiYsEMXEpc",
        "Wrong Google verification code")
require(page.value("link", "rel", "canonical", "href") == HOME, "Wrong canonical")
for rel in ("icon", "stylesheet"):
    page.value("link", "rel", rel, "href")
for name in ("description", "twitter:card", "twitter:title", "twitter:description", "twitter:image"):
    page.value("meta", "name", name, "content")
for prop in ("og:title", "og:type", "og:description", "og:url", "og:image"):
    page.value("meta", "property", prop, "content")
require(page.value("meta", "property", "og:url", "content") == HOME, "Wrong og:url")
for key, name in (("property", "og:image"), ("name", "twitter:image")):
    require(page.value("meta", key, name, "content") == HOME + "share.png", f"Wrong {name}")
png = (ROOT / "share.png").read_bytes()
require(png.startswith(b"\x89PNG\r\n\x1a\n") and png.endswith(b"\x00\x00\x00\x00IEND\xae\x42\x60\x82")
        and struct.unpack(">II", png[16:24]) == (1200, 630),
        "Expected 1200x630 PNG")
require(page.value("a", "class", "download", "href") == LATEST, "Wrong download link")
require("brew install --cask lu-zhengda/tap/updater" in html, "Wrong Homebrew command")
app = json.loads(page.text.get("script", "null"))
require(app and app["@type"] == "SoftwareApplication" and app["url"] == HOME
        and app["downloadUrl"] == LATEST and "macOS" in app["operatingSystem"]
        and app["offers"]["price"] == 0, "Invalid SoftwareApplication")
sitemap = ElementTree.parse(ROOT / "sitemap.xml")
require(sitemap.findtext("{*}url/{*}loc") == HOME, "Sitemap must list canonical URL")
robots = (ROOT / "robots.txt").read_text().splitlines()
require(robots == ["User-agent: *", "Allow: /", "Sitemap: " + HOME + "sitemap.xml"],
        "Expected public robots.txt with canonical sitemap")
print("Site OK: links, assets, metadata, download, sitemap and robots")
