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
import json
import sys


PROTOCOLS = {"TCP": "tcp", "UDP": "udp", "SCTP": None}


def _peer_cidrs(peer: dict, selector_cidrs: dict[str, list[str]], unresolved: list[str]) -> list[str]:
    if "ipBlock" in peer:
        block = peer["ipBlock"]
        cidrs = [block["cidr"]]
        for excluded in block.get("except", []):
            unresolved.append(f"ipBlock except {excluded} is not expressible as a single Fabric SG rule")
        return cidrs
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


def _ports(port: dict | None) -> list[tuple[str, int, int]]:
    if port is None:
        return [("all", 0, 0)]
    proto = PROTOCOLS.get(str(port.get("protocol", "TCP")).upper())
    if proto is None:
        raise ValueError(f"unsupported protocol {port.get('protocol')}")
    p = port.get("port")
    if p is None:
        return [(proto, 0, 0)]
    if isinstance(p, str):
        raise ValueError(f"named port {p!r} requires resolution to a numeric port")
    end = port.get("endPort", p)
    return [(proto, int(p), int(end))]


def _rules(peers: list[dict], ports: list[dict], selector_cidrs: dict[str, list[str]], unresolved: list[str]) -> list[dict]:
    out = []
    for peer in peers or [{}]:
        for cidr in _peer_cidrs(peer, selector_cidrs, unresolved):
            for port in ports or [{}]:
                for proto, start, end in _ports(port if port else None):
                    rule = {"protocol": proto, "cidr": cidr}
                    if start:
                        rule["from_port"] = start
                        rule["to_port"] = end
                    out.append(rule)
    return out


def translate(policy: dict, selector_cidrs: dict[str, list[str]] | None = None) -> tuple[dict, list[str]]:
    selector_cidrs = selector_cidrs or {}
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
                result["ingress"].extend(_rules(rule.get("from", []), rule.get("ports", []), selector_cidrs, unresolved))
        # Empty ingress list means deny all ingress (empty Fabric SG ingress).
    if "Egress" in types:
        spec = policy.get("spec", {})
        if spec.get("egress"):
            for rule in spec["egress"]:
                result["egress"].extend(_rules(rule.get("to", []), rule.get("ports", []), selector_cidrs, unresolved))
    return result, unresolved


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--selector-cidr", action="append", default=[], metavar="KEY=VALUE:CIDR")
    args = parser.parse_args()
    selector_cidrs: dict[str, list[str]] = {}
    for item in args.selector_cidr:
        try:
            selector, cidr = item.split(":", 1)
            selector_cidrs.setdefault(selector, []).append(cidr)
        except ValueError:
            parser.error(f"invalid --selector-cidr {item!r}")
    policy = json.load(sys.stdin)
    rules, unresolved = translate(policy, selector_cidrs)
    json.dump(rules, sys.stdout, indent=2)
    sys.stdout.write("\n")
    for message in unresolved:
        print("warning: " + message, file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
