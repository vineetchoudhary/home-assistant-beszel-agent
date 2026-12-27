"""What the documentation site needs besides the files in docs/. MkDocs runs this while it builds the site ("hooks" in mkdocs.yml).

Home Assistant shows each app's DOCS.md from the app's own folder, but MkDocs only reads docs/. So the guides stay where they are and
are added here. The links in all guides are written for GitHub and Home Assistant: an app's guide leads to this site with full addresses,
because Home Assistant shows it too. Here they become links within the site, and what the site doesn't have leads to GitHub.
"""
import posixpath
import re
from pathlib import Path

from markdown.extensions import Extension
from markdown.treeprocessors import Treeprocessor
from markdown.util import AMP_SUBSTITUTE
from mkdocs.plugins import get_plugin_logger
from mkdocs.structure.files import File

ROOT = Path(__file__).resolve().parent.parent
REPOSITORY = "vineetchoudhary/home-assistant-beszel-agent"
SITE = "https://home-assistant-beszel.dioss.org/"
FULL_LINK = re.compile(rf"https://(github\.com/{REPOSITORY}/blob|raw\.githubusercontent\.com/{REPOSITORY})/main/")
log = get_plugin_logger("pages")

# The file of each page, its address on the site, and what search engines show about it.
PAGES = {
    "docs/APPS.md": ("apps", "Which of the seven Beszel apps you need: one Hub for the readings, an Agent for each host with variants for disk health and GPUs, and the Bridge."),
    "docs/INSTALLATION.md": ("installation", "Install Beszel in Home Assistant step by step: add the repository, set up a Hub, configure an Agent and check the live readings."),
    "beszel_hub/DOCS.md": ("hub", "Run Beszel Hub as a Home Assistant app: setup, base paths behind a reverse proxy, automatic login, ports, backups and troubleshooting."),
    "beszel_agent/DOCS.md": ("agent", "Monitor CPU, memory, disk, network and app usage of Home Assistant in Beszel: setup, every option, several Hubs, tokens and certificates."),
    "beszel_agent_smart/DOCS.md": ("agent-smart", "Monitor the S.M.A.R.T. health of SATA, SAS and NVMe disks in Beszel, from Home Assistant: setup, options and how to select disks."),
    "beszel_agent_intel/DOCS.md": ("agent-intel", "Monitor Intel GPU usage and disk health in Beszel, from Home Assistant: setup, options and collectors for Arc, Xe and older GPUs."),
    "beszel_agent_amd/DOCS.md": ("agent-amd", "Monitor AMD GPU usage and disk health in Beszel, from Home Assistant: setup, options, collectors and what to check without readings."),
    "beszel_agent_nvidia/DOCS.md": ("agent-nvidia", "Monitor NVIDIA GPU usage and disk health in Beszel: what the host needs, why it can't be Home Assistant OS, setup and options."),
    "beszel_bridge/DOCS.md": ("bridge", "Bring Beszel Hub readings into Home Assistant as MQTT devices and entities: requirements, setup in three steps and troubleshooting."),
    "beszel_bridge/DOCKER.md": ("bridge/docker", "Run the standalone Beszel Bridge with Docker Compose, for Home Assistant Container or another Docker host: setup, login and updates."),
    "beszel_bridge/CONFIGURATION.md": ("bridge/configuration", "Every setting of Beszel Bridge: connections, monitoring profiles, component filters, optional entities, history retention and MQTT discovery."),
    "docs/dashboards/beszel/README.md": ("dashboards", "Home Assistant dashboard templates for Beszel Bridge: server overview, server detail, and storage with S.M.A.R.T. disk health."),
    "docs/dashboards/beszel/SETUP.md": ("dashboards/setup", "Import a Beszel dashboard into Home Assistant: copy the entity IDs, paste a template into the raw editor and find missing readings."),
    "docs/ARCHITECTURE.md": ("architecture", "How the Beszel apps for Home Assistant work together: Agents collect metrics, the Hub stores them and the Bridge publishes them over MQTT."),
    "docs/SECURITY.md": ("security", "How to report a vulnerability in the Beszel apps for Home Assistant, how downloads are checked and where credentials are kept."),
    "docs/CONTRIBUTING.md": ("contributing", "Report a problem with the Beszel apps for Home Assistant or submit a change: where to look first, the style and the tests to run."),
}

# The dashboard templates get a page each, with the YAML to copy: address, title and description.
TEMPLATES = {
    "docs/dashboards/beszel/server-overview.yaml": ("dashboards/server-overview", "Server overview", "A Home Assistant dashboard template with a server's status, resource usage and connection diagnostics from Beszel Bridge."),
    "docs/dashboards/beszel/server-detail.yaml": ("dashboards/server-detail", "Server detail", "A Home Assistant dashboard template with a server's current readings and history from Beszel Bridge, and a link to Beszel."),
    "docs/dashboards/beszel/storage-health.yaml": ("dashboards/storage-health", "Storage and SMART", "A Home Assistant dashboard template with filesystems, combined totals, disk health and readable uptime from Beszel Bridge."),
}

APP_GUIDES = [path for path in PAGES if not path.startswith("docs/")]


def on_config(config):
    config.markdown_extensions.append(LinksExtension())
    return config


def on_files(files, config):
    for file in files:
        if file.src_dir == config.docs_dir:
            file.edit_uri = f"docs/{file.src_uri}"

    for path in APP_GUIDES:
        add(files, File.generated(config, path, abs_src_path=str(ROOT / path)), path)
    for path, (_, title, description) in TEMPLATES.items():
        template = files.get_file_from_path(path.removeprefix("docs/"))
        files.remove(template)
        text = (
            f"# {title}\n\n{description}\n\n"
            "Follow the [dashboard setup guide](SETUP.md#import-a-template) to import it and replace its example entity IDs.\n\n"
            f"```yaml\n{template.content_string.rstrip()}\n```\n"
        )
        add(files, File.generated(config, template.src_uri.replace(".yaml", ".md"), content=text), path)

    Links.files = {file.edit_uri: file for file in files if file.inclusion.is_included()}
    for path, (address, *_) in (PAGES | TEMPLATES).items():
        Links.files[path].dest_uri = f"{address}/index.html"
    Links.addresses = {file.url.removeprefix("./"): file for file in Links.files.values()}
    return files


def add(files, file, path):
    file.edit_uri = path
    files.append(file)


def on_page_markdown(markdown, page, config, files):
    Links.page = page.file
    path = page.file.edit_uri
    if path in PAGES | TEMPLATES:
        page.meta["title"] = re.search(r"^# (.+)", markdown, re.M)[1]
        page.meta["description"] = (PAGES | TEMPLATES)[path][-1]
    elif "description" not in page.meta:
        log.warning(f"{path} needs an address and a description in docs/pages.py")
    return markdown


def on_serve(server, config, builder):      # the preview also shows changes to the guides outside docs/
    for path in APP_GUIDES:
        server.watch(str(ROOT / path))


class Links(Treeprocessor):
    page = None     # the one whose links these are
    files = {}      # what the site has, by its path in the repository
    addresses = {}  # the same, by its address on the site

    def run(self, root):
        for element in root.iter():
            for name in ("href", "src"):
                if name in element.attrib:
                    element.set(name, self.within_site(element.get(name)))

    def within_site(self, link):
        path, hash_sign, anchor = link.partition("#")
        if path.startswith(SITE):
            file = self.addresses.get(path.removeprefix(SITE))
            if not file:
                log.warning(f"{self.page.edit_uri} has a link to {path}, which isn't a page of this site")
                return link
            return self.from_here(file) + hash_sign + anchor
        path, is_full = FULL_LINK.subn("", path)
        if not is_full:
            if not path or AMP_SUBSTITUTE in link or re.match(r"[a-z]+:|/", path):      # an anchor on the same page, an e-mail address or another web site
                return link
            path = posixpath.normpath(posixpath.join(posixpath.dirname(self.page.edit_uri), path))
        if path in self.files:
            return self.from_here(self.files[path]) + hash_sign + anchor
        if not (ROOT / path).exists():
            log.warning(f"{self.page.edit_uri} has a link to {path}, which doesn't exist")
        return link if is_full else f"https://github.com/{REPOSITORY}/blob/main/{path}{hash_sign}{anchor}"

    def from_here(self, file):
        return posixpath.relpath(file.src_uri, posixpath.dirname(self.page.src_uri) or ".")


class LinksExtension(Extension):
    def extendMarkdown(self, md):
        md.treeprocessors.register(Links(md), "links", 1)      # right before MkDocs checks the links
