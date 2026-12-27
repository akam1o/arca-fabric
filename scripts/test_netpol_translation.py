#!/usr/bin/env python3
"""Unit tests for the NetworkPolicy translation helpers."""

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import netpol_controller as ctrl
import netpol_to_fabric_sg as sg


class NetpolToFabricSGTest(unittest.TestCase):
    def test_sctp_and_named_port(self):
        policy = {
            "spec": {
                "policyTypes": ["Ingress"],
                "ingress": [{
                    "from": [{"ipBlock": {"cidr": "10.1.0.0/24", "except": ["10.1.0.128/25"]}}],
                    "ports": [{"protocol": "SCTP", "port": "sctp-port"}],
                }],
            }
        }
        rules, unresolved = sg.translate(policy, named_ports={"sctp-port": 9000})
        self.assertEqual(unresolved, [])
        self.assertEqual(rules["ingress"], [{
            "protocol": "sctp", "cidr": "10.1.0.0/25", "from_port": 9000, "to_port": 9000,
        }])

    def test_missing_named_port_is_reported_not_widened(self):
        policy = {
            "spec": {
                "policyTypes": ["Ingress"],
                "ingress": [{"ports": [{"protocol": "TCP", "port": "http"}]}],
            }
        }
        rules, unresolved = sg.translate(policy)
        self.assertEqual(rules["ingress"], [])
        self.assertTrue(any("named port" in w for w in unresolved))

    def test_except_excludes_all(self):
        cidrs = sg.subtract_except("10.0.0.0/24", ["10.0.0.0/24"], [])
        self.assertEqual(cidrs, [])


class NetpolControllerTest(unittest.TestCase):
    def setUp(self):
        self.pods = [
            {
                "metadata": {"namespace": "default", "labels": {"app": "target"}},
                "status": {"podIP": "10.40.1.10"},
                "spec": {"containers": [{"ports": [
                    {"name": "sctp-port", "containerPort": 9000, "protocol": "SCTP"},
                    {"name": "http", "containerPort": 8080, "protocol": "TCP"},
                ]}]},
            },
            {
                "metadata": {"namespace": "default", "labels": {"app": "client"}},
                "status": {"podIP": "10.40.1.11"},
                "spec": {"containers": [{"ports": [
                    {"name": "sctp-port", "containerPort": 9000, "protocol": "SCTP"},
                ]}]},
            },
        ]
        self.namespaces = [{"metadata": {"name": "default", "labels": {}}}]

    def test_named_sctp_and_except(self):
        policy = {
            "metadata": {"namespace": "default", "name": "p"},
            "spec": {
                "podSelector": {"matchLabels": {"app": "target"}},
                "policyTypes": ["Ingress"],
                "ingress": [{
                    "from": [{"ipBlock": {"cidr": "10.1.0.0/24", "except": ["10.1.0.0/25"]}}],
                    "ports": [{"protocol": "SCTP", "port": "sctp-port"}],
                }],
            },
        }
        warnings = []
        result = ctrl.desired_rules(self.pods[0], [policy], self.pods, self.namespaces, warnings)
        self.assertIsNotNone(result)
        ingress, _ = result
        self.assertEqual(warnings, [])
        self.assertIn({
            "protocol": "sctp", "cidr": "10.1.0.128/25", "from_port": 9000, "to_port": 9000,
        }, ingress)
        self.assertEqual(len(ingress), 1)

    def test_named_port_resolution_from_peer_pods_for_egress(self):
        policy = {
            "metadata": {"namespace": "default", "name": "e"},
            "spec": {
                "podSelector": {"matchLabels": {"app": "client"}},
                "policyTypes": ["Egress"],
                "egress": [{
                    "to": [{"podSelector": {"matchLabels": {"app": "target"}}}],
                    "ports": [{"protocol": "SCTP", "port": "sctp-port"}],
                }],
            },
        }
        warnings = []
        _, egress = ctrl.desired_rules(self.pods[1], [policy], self.pods, self.namespaces, warnings)
        self.assertEqual(warnings, [])
        self.assertIn({
            "protocol": "sctp", "cidr": "10.40.1.10/32", "from_port": 9000, "to_port": 9000,
        }, egress)

    def test_unresolvable_named_port_skipped(self):
        policy = {
            "metadata": {"namespace": "default", "name": "bad"},
            "spec": {
                "podSelector": {"matchLabels": {"app": "target"}},
                "policyTypes": ["Ingress"],
                "ingress": [{"ports": [{"protocol": "TCP", "port": "missing"}]}],
            },
        }
        warnings = []
        ingress, _ = ctrl.desired_rules(self.pods[0], [policy], self.pods, self.namespaces, warnings)
        self.assertEqual(ingress, [])
        self.assertTrue(any("missing" in w for w in warnings))


if __name__ == "__main__":
    unittest.main()
