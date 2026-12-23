"""Minimal Neutron ML2 mechanism driver skeleton for arca-fabric.

The driver translates Neutron network/subnet/port post-commit events into
requests against the Fabric controller's Neutron-compatible v2.0 API.

It is intentionally dependency-light so it can be exercised without a full
Neutron server. In a Neutron deployment it would subclass
``neutron_lib.api.MechanismDriver`` and be registered under
``ml2.mechanism_drivers``.
"""

from __future__ import annotations

import json
import os
import urllib.error
import urllib.request


class ArcaClient:
    def __init__(self, controller: str | None = None, token: str | None = None):
        self.controller = (controller or os.environ.get("ARCA_CONTROLLER", "http://127.0.0.1:8080")).rstrip("/")
        self.token = token if token is not None else os.environ.get("ARCA_TOKEN", "")

    def request(self, method: str, path: str, body: dict | None = None):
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
            try:
                payload = json.loads(raw) if raw else None
            except json.JSONDecodeError:
                payload = raw.decode(errors="replace")
            raise RuntimeError(f"arca-fabric HTTP {exc.code}: {payload}") from exc


class ArcaMechanismDriver:
    """ML2 mechanism driver methods mapped to Fabric resources."""

    def __init__(self, controller: str | None = None, token: str | None = None):
        self.client = ArcaClient(controller, token)

    def create_network_postcommit(self, context):
        network = context.current
        body = {
            "network": {
                "id": network["id"],
                "name": network.get("name") or network["id"],
                "tenant_id": network.get("tenant_id") or network.get("project_id") or "neutron",
                # Fabric needs a VPC CIDR at network creation; an ML2 extension
                # can supply it. This skeleton requires it explicitly.
                "cidr": network["cidr"],
            }
        }
        self.client.request("POST", "/v2.0/networks", body)

    def delete_network_postcommit(self, context):
        self.client.request("DELETE", f"/v2.0/networks/{context.current['id']}")

    def create_subnet_postcommit(self, context):
        subnet = context.current
        body = {
            "subnet": {
                "id": subnet["id"],
                "name": subnet.get("name") or subnet["id"],
                "network_id": subnet["network_id"],
                "cidr": subnet["cidr"],
                "ip_version": subnet.get("ip_version", 4),
            }
        }
        self.client.request("POST", "/v2.0/subnets", body)

    def delete_subnet_postcommit(self, context):
        self.client.request("DELETE", f"/v2.0/subnets/{context.current['id']}")

    def create_port_postcommit(self, context):
        port = context.current
        fixed = port.get("fixed_ips") or []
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
                "binding:host_id": port.get("binding:host_id") or port.get("host_id") or "",
                "binding:profile": port.get("binding:profile") or {},
            }
        }
        self.client.request("POST", "/v2.0/ports", body)

    def update_port_postcommit(self, context):
        # Fabric ports are immutable in the current API; replace binding by
        # recreating the port when Neutron reports a host/profile change.
        old = getattr(context, "original", None) or {}
        current = context.current
        if old.get("binding:host_id") == current.get("binding:host_id") and old.get("binding:profile") == current.get("binding:profile"):
            return
        self.delete_port_postcommit(context)
        self.create_port_postcommit(context)

    def delete_port_postcommit(self, context):
        self.client.request("DELETE", f"/v2.0/ports/{context.current['id']}")
