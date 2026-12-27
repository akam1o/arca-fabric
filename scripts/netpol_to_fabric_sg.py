#!/usr/bin/env python3
"""Translate a Kubernetes NetworkPolicy into Fabric security-group rules.

This is a small, dependency-free helper for the v0.7 NetworkPolicy slice. It
handles ipBlock peers and protocol/port rules directly. Selector peers
(podSelector/namespaceSelector) are expanded only when the caller provides a
mapping of selector labels to CIDRs; otherwise they are reported as unresolved
so an operator does not silently widen a policy.

Usage:
  kubectl get networkpolicy -n ns NAME -o json | \
    ./scripts/netpol_to_fabric_sg.py [--selector-cidr key=value:10.0.1.0/24 ...]
"""

from __future__ import annotations

import argparse
import ipaddress
import json
import sys


PROTOCOLS = {"TCP": "tcp", "UDP": "udp", "SCTP": "sctp"}


def subtract_except(cidr: str, excepts: list[str], unresolved: list[str]) -> list[str]:
    """Return the CIDRs covered by cidr minus the except list."""
    try:
        networks = [ipaddress.ip_network(cidr, strict=False)]
    except ValueError as exc:
        unresolved.append(f"invalid ipBlock cidr {cidr!r}: {exc}")
        return []
    for raw in excepts or []:
        try:
            excluded = ipaddress.ip_network(raw, strict=False)
        except ValueError as exc:
            unresolved.append(f"invalid ipBlock except {raw!r}: {exc}")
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
                unresolved.append(f"ipBlock except {raw} does not overlap cleanly with {net}")
                remaining.append(net)
        networks = remaining
    if not networks and (excepts or []):
        unresolved.append(f"ipBlock {cidr} with except {excepts} excludes all addresses")
    return [str(net) for net in networks]


def _peer_cidrs(peer: dict, selector_cidrs: dict[str, list[str]], unresolved: list[str]) -> list[str]:
    if "ipBlock" in peer:
        block = peer["ipBlock"]
        return subtract_except(block["cidr"], block.get("except", []), unresolved)
    selector = peer.get("podSelector") or peer.get("namespaceSelector")
    if selector is None:
        return ["0.0.0.0/0"]
    match = selector.get("matchLabels") or {}
    cidrs: list[str] = []
    for key, value in match.items():
        cidrs.extend(selector_cidrs.get(f"{key}={value}", []))
    if not cidrs:
        unresolved.append(f"selector peer {json.dumps(peer, sort_keys=True)} has no --selector-cidr mapping")
    return cidrs


def _ports(port: dict | None, named_ports: dict[str, int], unresolved: list[str]) -> list[tuple[str, int, int]]:
    if port is None:
        return [("all", 0, 0)]
    raw_proto = str(port.get("protocol", "TCP")).upper()
    proto = PROTOCOLS.get(raw_proto)
    if proto is None:
        unresolved.append(f"unsupported protocol {port.get('protocol')} skipped")
        return []
    p = port.get("port")
    if p is None:
        return [(proto, 0, 0)]
    if isinstance(p, str):
        if p not in named_ports:
            unresolved.append(f"named port {p!r} has no --named-port mapping; rule skipped")
            return []
        p = named_ports[p]
    end = port.get("endPort", p)
    return [(proto, int(p), int(end))]


def _rules(peers: list[dict], ports: list[dict], selector_cidrs: dict[str, list[str]], named_ports: dict[str, int], unresolved: list[str]) -> list[dict]:
    out = []
    for peer in peers or [{}]:
        for cidr in _peer_cidrs(peer, selector_cidrs, unresolved):
            for port in ports or [{}]:
                for proto, start, end in _ports(port if port else None, named_ports, unresolved):
                    rule = {"protocol": proto, "cidr": cidr}
                    if start:
                        rule["from_port"] = start
                        rule["to_port"] = end
                    out.append(rule)
    return out


def translate(policy: dict, selector_cidrs: dict[str, list[str]] | None = None, named_ports: dict[str, int] | None = None) -> tuple[dict, list[str]]:
    selector_cidrs = selector_cidrs or {}
    named_ports = named_ports or {}
    unresolved: list[str] = []
    types = policy.get("spec", {}).get("policyTypes", [])
    if not types:
        types = ["Ingress"] if policy.get("spec", {}).get("ingress") is not None else []
        if policy.get("spec", {}).get("egress") is not None:
            types.append("Egress")
    result = {"ingress": [], "egress": []}
    if "Ingress" in types:
        spec = policy.get("spec", {})
        if spec.get("ingress"):
            for rule in spec["ingress"]:
                result["ingress"].extend(_rules(rule.get("from", []), rule.get("ports", []), selector_cidrs, named_ports, unresolved))
        # Empty ingress list means deny all ingress (empty Fabric SG ingress).
    if "Egress" in types:
        spec = policy.get("spec", {})
        if spec.get("egress"):
            for rule in spec["egress"]:
                result["egress"].extend(_rules(rule.get("to", []), rule.get("ports", []), selector_cidrs, named_ports, unresolved))
    return result, unresolved


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--selector-cidr", action="append", default=[], metavar="KEY=VALUE:CIDR")
    parser.add_argument("--named-port", action="append", default=[], metavar="NAME=PORT")
    args = parser.parse_args()
    named_ports: dict[str, int] = {}
    for item in args.named_port:
        try:
            name, port = item.split("=", 1)
            named_ports[name] = int(port)
        except ValueError:
            parser.error(f"invalid --named-port {item!r}")
    selector_cidrs: dict[str, list[str]] = {}
    for item in args.selector_cidr:
        try:
            selector, cidr = item.split(":", 1)
            selector_cidrs.setdefault(selector, []).append(cidr)
        except ValueError:
            parser.error(f"invalid --selector-cidr {item!r}")
    policy = json.load(sys.stdin)
    rules, unresolved = translate(policy, selector_cidrs, named_ports)
    json.dump(rules, sys.stdout, indent=2)
    sys.stdout.write("\n")
    for message in unresolved:
        print("warning: " + message, file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
