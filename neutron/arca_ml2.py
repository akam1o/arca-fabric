"""Neutron ML2 mechanism driver for arca-fabric.

The driver translates Neutron network/subnet/port post-commit events into
requests against the Fabric controller's Neutron-compatible v2.0 API.

Neutron creates a network before its subnets, while a Fabric VPC requires a
CIDR. The driver therefore creates the Fabric VPC when the first subnet is
created (or immediately if a ``cidr`` extension field is present on the
network) and removes it on network deletion.

It is dependency-light at import time so it can also be exercised directly
with fake contexts; inside a real Neutron server it subclasses
``neutron_lib.plugins.ml2.api.MechanismDriver``.
"""

from __future__ import annotations

import json
import os
import urllib.error
import urllib.request

try:
    from neutron_lib.api.definitions import portbindings
    from neutron_lib.plugins.ml2.api import MechanismDriver
except ImportError:  # allow direct import outside a Neutron environment
    portbindings = None

    class MechanismDriver:  # type: ignore[no-redef]
        pass


class ArcaClient:
    def __init__(self, controller: str | None = None, token: str | None = None):
        self.controller = (controller or os.environ.get("ARCA_CONTROLLER", "http://127.0.0.1:8080")).rstrip("/")
        self.token = token if token is not None else os.environ.get("ARCA_TOKEN", "")

    def request(self, method: str, path: str, body: dict | None = None, allow_status: tuple[int, ...] = ()):
        data = None
        headers = {"Accept": "application/json"}
        if body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        req = urllib.request.Request(self.controller + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=15) as resp:
                raw = resp.read()
                return resp.status, (json.loads(raw) if raw else None)
        except urllib.error.HTTPError as exc:
            raw = exc.read()
            if exc.code in allow_status:
                return exc.code, None
            try:
                payload = json.loads(raw) if raw else None
            except json.JSONDecodeError:
                payload = raw.decode(errors="replace")
            raise RuntimeError(f"arca-fabric HTTP {exc.code}: {payload}") from exc


class ArcaMechanismDriver(MechanismDriver):
    """ML2 mechanism driver mapped to Fabric VPC/subnet/port resources."""

    def __init__(self, controller: str | None = None, token: str | None = None):
        self.client = ArcaClient(controller, token)

    def initialize(self):
        pass

    def bind_port(self, context):
        # Fabric owns the host datapath (TAP/vhost); report the port as bound
        # to the first segment with an opaque L2 VIF type.
        segments = context.segments_to_bind
        if not segments or portbindings is None:
            return
        vif_details = {portbindings.VIF_DETAILS_CONNECTIVITY: portbindings.CONNECTIVITY_L2}
        context.set_binding(segments[0]["id"], portbindings.VIF_TYPE_OTHER, vif_details)

    def _ensure_network(self, network: dict, cidr: str) -> None:
        net_id = network["id"]
        status, _ = self.client.request("GET", f"/v2.0/networks/{net_id}", allow_status=(404,))
        if status == 404:
            body = {
                "network": {
                    "id": net_id,
                    "name": network.get("name") or net_id,
                    "tenant_id": network.get("tenant_id") or network.get("project_id") or "neutron",
                    "cidr": cidr,
                }
            }
            self.client.request("POST", "/v2.0/networks", body, allow_status=(409,))

    def create_network_postcommit(self, context):
        network = context.current
        # Fabric needs a CIDR; if the network carries one via an extension,
        # create the VPC now, otherwise wait for create_subnet_postcommit.
        cidr = network.get("cidr") if hasattr(network, "get") else None
        if cidr:
            self._ensure_network(network, cidr)

    def delete_network_postcommit(self, context):
        self.client.request("DELETE", f"/v2.0/networks/{context.current['id']}", allow_status=(404,))

    def create_subnet_postcommit(self, context):
        subnet = context.current
        network = context.network.current
        self._ensure_network(network, subnet["cidr"])
        body = {
            "subnet": {
                "id": subnet["id"],
                "name": subnet.get("name") or subnet["id"],
                "network_id": subnet["network_id"],
                "cidr": subnet["cidr"],
                "ip_version": subnet.get("ip_version", 4),
            }
        }
        self.client.request("POST", "/v2.0/subnets", body, allow_status=(409,))

    def delete_subnet_postcommit(self, context):
        self.client.request("DELETE", f"/v2.0/subnets/{context.current['id']}", allow_status=(404,))

    def create_port_postcommit(self, context):
        port = context.current
        fixed = port.get("fixed_ips") or []
        profile = port.get("binding:profile") or {}
        body = {
            "port": {
                "id": port["id"],
                "name": port.get("name") or port["id"],
                "network_id": port["network_id"],
                "mac_address": port.get("mac_address"),
                "fixed_ips": [
                    {"subnet_id": f["subnet_id"], "ip_address": f.get("ip_address", "")}
                    for f in fixed
                ],
                "binding:host_id": port.get("binding:host_id") or "unbound",
                "binding:profile": profile,
            }
        }
        self.client.request("POST", "/v2.0/ports", body, allow_status=(409,))

    def update_port_postcommit(self, context):
        old = getattr(context, "original", None) or {}
        current = context.current
        if old.get("binding:host_id") == current.get("binding:host_id") and old.get("binding:profile") == current.get("binding:profile"):
            return
        self.delete_port_postcommit(context)
        self.create_port_postcommit(context)

    def delete_port_postcommit(self, context):
        self.client.request("DELETE", f"/v2.0/ports/{context.current['id']}", allow_status=(404,))
