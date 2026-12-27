---
title: Monitor Home Assistant and other machines
description: Beszel as Home Assistant apps. Run a Hub to view readings and an Agent on each monitored host, and bring the readings into your dashboards with the Bridge.
hide:
  - navigation
  - toc
---

<div class="hero" markdown>
<div class="hero-text" markdown>

# Monitor Home Assistant and other machines

Seven apps bring the server monitor [Beszel](https://github.com/henrygd/beszel) to Home Assistant. Run a Hub to view readings and an Agent on each monitored host. The Bridge puts the readings into your dashboards.

[Get started](INSTALLATION.md){ .md-button .md-button--primary }
[Which apps you need](APPS.md){ .md-button }

</div>
<figure markdown>

![CPU, memory, disk and network of a server in Beszel Hub](screenshots/13-beszel-dashboard.webp){ width=1920 height=1080 }

</figure>
</div>

## Seven apps, three jobs { .center }

<div class="grid cards jobs" markdown>

-   :material-server:{ .lg } __Agent__

    Collects CPU, memory, disk, network and app usage of Home Assistant. Variants add disk health and GPU metrics. For other machines, use [Beszel's own Agent](https://beszel.dev/guide/agent-installation).

    [Agent](../beszel_agent/DOCS.md) · [S.M.A.R.T.](../beszel_agent_smart/DOCS.md) · [Intel GPU](../beszel_agent_intel/DOCS.md) · [AMD GPU](../beszel_agent_amd/DOCS.md) · [NVIDIA GPU](../beszel_agent_nvidia/DOCS.md)

-   :material-monitor-dashboard:{ .lg } __Hub__

    Stores the readings of all Agents and shows them in Beszel's web interface. One Hub is enough, and it can be one that you already have.

    [Hub](../beszel_hub/DOCS.md)

-   :material-bridge:{ .lg } __Bridge__

    Brings Hub readings into Home Assistant through MQTT, as devices and entities for your dashboards. It's optional.

    [Bridge](../beszel_bridge/DOCS.md) · [Dashboards](dashboards/beszel/README.md)

</div>

## Quick installation { .center }

<div class="steps" markdown>

In Home Assistant OS, add this repository with the button, or paste its address into **Settings > Apps > Install app > ⋮ > Repositories**.

[:material-home-assistant: Add it to my Home Assistant](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fvineetchoudhary%2Fhome-assistant-beszel-agent){ .md-button .md-button--primary }

```text
https://github.com/vineetchoudhary/home-assistant-beszel-agent
```

1. Use an existing Hub, or [set up Beszel Hub](../beszel_hub/DOCS.md) and create its first account.
2. Install **Beszel Agent**. In the Hub, choose **Add System**, copy its public key and token into the Agent's `key` and `token` options, and set `hub_url` to your Hub's address.
3. Save and start the Agent, then check the Hub for live metrics.

</div>

[The full setup, with pictures :material-arrow-right:](INSTALLATION.md){ .more }

## Readings in your dashboards { .center }

Set up connections, choose monitoring profiles and explain missing readings in the Bridge's web interface. Dashboard templates show the readings with standard Home Assistant cards.

<div class="pictures" markdown>
<figure markdown>

![Beszel Bridge with its connections and monitored systems](screenshots/beszel-bridge/web-overview-dark.webp#only-dark){ width=1280 height=816 loading=lazy }
![Beszel Bridge with its connections and monitored systems](screenshots/beszel-bridge/web-overview-light.webp#only-light){ width=1280 height=816 loading=lazy }

</figure>
<figure markdown>

![A Home Assistant dashboard with a server's status, CPU and memory usage](screenshots/beszel-bridge/overview-desktop.webp){ width=1280 height=720 loading=lazy }

</figure>
</div>

[Set up the Bridge :material-arrow-right:](../beszel_bridge/DOCS.md){ .more }

Using Home Assistant Container or another Docker host? [Install the standalone Bridge with Docker Compose.](../beszel_bridge/DOCKER.md)
{ .center }

<div class="grid cards facts" markdown>

-   __A community project.__ It isn't made by the authors of Beszel. Their project is at [github.com/henrygd/beszel](https://github.com/henrygd/beszel).

-   __Open source.__ Free, under the [MIT License](../LICENSE). [Report an issue](https://github.com/vineetchoudhary/home-assistant-beszel-agent/issues) or [contribute](CONTRIBUTING.md).

</div>
