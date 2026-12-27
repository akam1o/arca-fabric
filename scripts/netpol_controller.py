#!/usr/bin/env python3
"""Minimal Kubernetes NetworkPolicy controller for arca-fabric.

It reads NetworkPolicies and Pods from a Kubernetes cluster (via kubectl), maps
each Pod IP to a Fabric Port, translates matching policies into Fabric security
group rules, and updates the Port's security groups through the controller API.

L3/L4 selectors supported by Fabric SGs are translated. SCTP, named ports
(resolved from Pod container ports), and ipBlock except lists (expanded into
multiple CIDRs) are supported. Anything that still cannot be expressed is
reported and skipped rather than widened.
"""

from __future__ import annotations

import argparse
import ipaddress
import json
import os
import shlex
import subprocess
import sys
import time
import urllib.error
import urllib.request


def subtract_except(cidr: str, excepts: list[str], warnings: list[str]) -> list[str]:
    try:
        networks = [ipaddress.ip_network(cidr, strict=False)]
    except ValueError as exc:
        warnings.append(f"invalid ipBlock cidr {cidr!r}: {exc}")
        return []
    for raw in excepts or []:
        try:
            excluded = ipaddress.ip_network(raw, strict=False)
        except ValueError as exc:
            warnings.append(f"invalid ipBlock except {raw!r}: {exc}")
            continue
        remaining = []
        for net in networks:
            if net.version != excluded.version:
                remaining.append(net)
            elif excluded == net:
                continue
            elif excluded.subnet_of(net):
                remaining.extend(net.address_exclude(excluded))
            elif net.subnet_of(excluded):
                continue
            else:
                warnings.append(f"ipBlock except {raw} does not overlap cleanly with {net}")
                remaining.append(net)
        networks = remaining
    if not networks and (excepts or []):
        warnings.append(f"ipBlock {cidr} with except {excepts} excludes all addresses")
    return [str(net) for net in networks]


class Client:
    def __init__(self, base: str, token: str):
        self.base = base.rstrip("/")
        self.token = token

    def request(self, method: str, path: str, body=None, allow_404=False):
        data = json.dumps(body).encode() if body is not None else None
        headers = {"Accept": "application/json"}
        if data is not None:
            headers["Content-Type"] = "application/json"
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        req = urllib.request.Request(self.base + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=15) as resp:
                raw = resp.read()
                return json.loads(raw) if raw else None
        except urllib.error.HTTPError as exc:
            if allow_404 and exc.code == 404:
                return None
            raise RuntimeError(f"fabric HTTP {exc.code}: {exc.read().decode(errors='replace')}") from exc


def kubectl_json(kubectl: str, *args: str):
    cmd = shlex.split(kubectl) + list(args) + ["-o", "json"]
    out = subprocess.check_output(cmd, text=True)
    return json.loads(out)


def labels_match(selector: dict | None, labels: dict) -> bool:
    selector = selector or {}
    for k, v in (selector.get("matchLabels") or {}).items():
        if labels.get(k) != v:
            return False
    for expr in selector.get("matchExpressions") or []:
        key = expr.get("key")
        op = expr.get("operator")
        values = expr.get("values") or []
        if op == "In":
            if labels.get(key) not in values:
                return False
        elif op == "NotIn":
            if labels.get(key) in values:
                return False
        elif op == "Exists":
            if key not in labels:
                return False
        elif op == "DoesNotExist":
            if key in labels:
                return False
        else:
            return False
    return True


def pod_ip(pod: dict) -> str:
    status = pod.get("status") or {}
    return status.get("podIP") or ""


def policy_types(policy: dict) -> list[str]:
    spec = policy.get("spec") or {}
    types = list(spec.get("policyTypes") or [])
    if not types:
        if spec.get("ingress") is not None:
            types.append("Ingress")
        if spec.get("egress") is not None:
            types.append("Egress")
    return types


def peer_pods(peer: dict, policy_ns: str, pods: list[dict], namespaces: list[dict]) -> list[dict]:
    if not peer or "ipBlock" in peer:
        return []
    ns_sel = peer.get("namespaceSelector")
    pod_sel = peer.get("podSelector")
    selected_ns = {policy_ns}
    if ns_sel is not None:
        selected_ns = {
            n["metadata"]["name"]
            for n in namespaces
            if labels_match(ns_sel, (n.get("metadata") or {}).get("labels") or {})
        }
    matched = []
    for pod in pods:
        meta = pod.get("metadata") or {}
        if meta.get("namespace") not in selected_ns:
            continue
        if pod_sel is not None and not labels_match(pod_sel, meta.get("labels") or {}):
            continue
        matched.append(pod)
    return matched


def resolve_peer(peer: dict, policy_ns: str, pods: list[dict], namespaces: list[dict], warnings: list[str]) -> list[str]:
    if not peer:
        return ["0.0.0.0/0"]
    if "ipBlock" in peer:
        block = peer["ipBlock"]
        return subtract_except(block["cidr"], block.get("except") or [], warnings)
    cidrs = []
    for pod in peer_pods(peer, policy_ns, pods, namespaces):
        ip = pod_ip(pod)
        if ip:
            cidrs.append(ip + "/32")
    if not cidrs:
        warnings.append(f"peer {json.dumps(peer, sort_keys=True)} resolved to no pods; rule skipped")
    return cidrs


def named_port_values(name: str, proto: str, target_pods: list[dict]) -> list[int]:
    values = set()
    for pod in target_pods:
        for container in (pod.get("spec") or {}).get("containers") or []:
            for cp in container.get("ports") or []:
                if str(cp.get("protocol", "TCP")).upper() != proto:
                    continue
                if cp.get("name") == name and cp.get("containerPort") is not None:
                    values.add(int(cp["containerPort"]))
    return sorted(values)


def resolve_ports(ports: list[dict], direction: str, selected_pods: list[dict], peer_pod_list: list[dict], warnings: list[str]) -> list[dict]:
    if not ports:
        return [{"protocol": "all", "from_port": 0, "to_port": 0}]
    out = []
    for p in ports:
        proto = str(p.get("protocol", "TCP")).upper()
        if proto not in ("TCP", "UDP", "SCTP"):
            warnings.append(f"unsupported protocol {proto} skipped")
            continue
        port = p.get("port")
        if port is None:
            out.append({"protocol": proto.lower(), "from_port": 0, "to_port": 0})
            continue
        if isinstance(port, str):
            target_pods = selected_pods if direction == "ingress" else (peer_pod_list or selected_pods)
            values = named_port_values(port, proto, target_pods)
            if not values:
                warnings.append(f"named port {port!r} ({proto}) could not be resolved; rule skipped")
                continue
            for value in values:
                end = int(p.get("endPort", value))
                out.append({"protocol": proto.lower(), "from_port": value, "to_port": end})
            continue
        start, end = int(port), int(p.get("endPort", port))
        out.append({"protocol": proto.lower(), "from_port": start, "to_port": end})
    return out


def translate_rules(rule_list: list[dict], direction: str, policy_ns: str, selected_pods: list[dict], pods: list[dict], namespaces: list[dict], warnings: list[str]) -> list[dict]:
    out = []
    for rule in rule_list or [{}]:
        peer_key = "from" if direction == "ingress" else "to"
        peers = rule.get(peer_key) or [{}]
        ports = rule.get("ports") or []
        for peer in peers:
            cidrs = resolve_peer(peer, policy_ns, pods, namespaces, warnings)
            ppods = peer_pods(peer, policy_ns, pods, namespaces)
            for pr in resolve_ports(ports, direction, selected_pods, ppods, warnings):
                for cidr in cidrs:
                    out.append({"protocol": pr["protocol"], "cidr": cidr, "from_port": pr["from_port"], "to_port": pr["to_port"]})
    return out


def desired_rules(pod: dict, policies: list[dict], pods: list[dict], namespaces: list[dict], warnings: list[str]) -> tuple[list[dict], list[dict]] | None:
    meta = pod.get("metadata") or {}
    ns = meta.get("namespace")
    labels = meta.get("labels") or {}
    selected = [p for p in policies if (p.get("metadata") or {}).get("namespace") == ns and labels_match((p.get("spec") or {}).get("podSelector"), labels)]
    if not selected:
        return None
    selected_pods = [
        p for p in pods
        if (p.get("metadata") or {}).get("namespace") == ns
        and any(
            labels_match((pol.get("spec") or {}).get("podSelector"), (p.get("metadata") or {}).get("labels") or {})
            for pol in selected
        )
    ]
    ingress_selected = any("Ingress" in policy_types(p) for p in selected)
    egress_selected = any("Egress" in policy_types(p) for p in selected)
    ingress = [{"protocol": "all", "cidr": "0.0.0.0/0", "from_port": 0, "to_port": 0}]
    egress = [{"protocol": "all", "cidr": "0.0.0.0/0", "from_port": 0, "to_port": 0}]
    if ingress_selected:
        ingress = []
        for p in selected:
            if "Ingress" in policy_types(p):
                rules = (p.get("spec") or {}).get("ingress") or []
                if rules:
                    ingress.extend(translate_rules(rules, "ingress", ns, selected_pods, pods, namespaces, warnings))
    if egress_selected:
        egress = []
        for p in selected:
            if "Egress" in policy_types(p):
                rules = (p.get("spec") or {}).get("egress") or []
                if rules:
                    egress.extend(translate_rules(rules, "egress", ns, selected_pods, pods, namespaces, warnings))
    return ingress, egress


def clean_rule(r: dict) -> dict:
    out = {"protocol": r["protocol"], "cidr": r["cidr"]}
    if r.get("from_port"):
        out["from_port"] = r["from_port"]
        out["to_port"] = r["to_port"]
    return out


def sync(client: Client, kubectl: str) -> None:
    pods = kubectl_json(kubectl, "get", "pods", "-A").get("items", [])
    policies = kubectl_json(kubectl, "get", "networkpolicies", "-A").get("items", [])
    namespaces = kubectl_json(kubectl, "get", "namespaces").get("items", [])
    fabric_ports = client.request("GET", "/v1/ports") or []
    sgs = {sg["id"]: sg for sg in (client.request("GET", "/v1/security-groups") or [])}
    warnings: list[str] = []
    pod_by_ip = {pod_ip(p): p for p in pods if pod_ip(p)}
    for fp in fabric_ports:
        pod = pod_by_ip.get(fp["ip"])
        if not pod:
            continue
        desired = desired_rules(pod, policies, pods, namespaces, warnings)
        current_sgs = [s for s in (fp.get("security_group_ids") or []) if not s.startswith("np-")]
        if desired is None:
            if len(current_sgs) != len(fp.get("security_group_ids") or []):
                client.request("PUT", "/v1/ports/" + fp["id"], {"security_groups": current_sgs})
            continue
        ingress, egress = desired
        sg_id = "np-" + fp["id"]
        body = {
            "id": sg_id,
            "tenant_id": fp["tenant_id"],
            "vpc_id": fp["vpc_id"],
            "name": sg_id,
            "ingress": [clean_rule(r) for r in ingress],
            "egress": [clean_rule(r) for r in egress],
        }
        if sg_id in sgs:
            client.request("PUT", "/v1/security-groups/" + sg_id, {"ingress": body["ingress"], "egress": body["egress"]})
        else:
            client.request("POST", "/v1/security-groups", body)
        want_sgs = sorted(current_sgs + [sg_id])
        if want_sgs != (fp.get("security_group_ids") or []):
            client.request("PUT", "/v1/ports/" + fp["id"], {"security_groups": want_sgs})
    for w in warnings:
        print("warning:", w, file=sys.stderr)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--controller", default=os.environ.get("ARCA_CONTROLLER", "http://127.0.0.1:8080"))
    parser.add_argument("--token", default=os.environ.get("ARCA_TOKEN", ""))
    parser.add_argument("--kubectl", default=os.environ.get("KUBECTL", "kubectl"))
    parser.add_argument("--once", action="store_true")
    parser.add_argument("--interval", type=float, default=2.0)
    args = parser.parse_args()
    client = Client(args.controller, args.token)
    while True:
        sync(client, args.kubectl)
        if args.once:
            return 0
        time.sleep(args.interval)


if __name__ == "__main__":
    raise SystemExit(main())
