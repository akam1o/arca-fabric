#!/usr/bin/env python3
"""Tiny TCP throughput probe for lab netns endpoints (stdlib only)."""

from __future__ import annotations

import argparse
import socket
import time


def run_server(port: int) -> None:
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", port))
    srv.listen(1)
    print("READY", flush=True)
    conn, _ = srv.accept()
    total = 0
    start = time.monotonic()
    while True:
        data = conn.recv(1 << 20)
        if not data:
            break
        total += len(data)
    elapsed = time.monotonic() - start
    conn.close()
    srv.close()
    print(f"bytes={total} seconds={elapsed:.6f} mbit={total * 8 / max(elapsed, 1e-9) / 1e6:.2f}", flush=True)


def run_client(host: str, port: int, seconds: float) -> None:
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.connect((host, port))
    payload = b"x" * (1 << 16)
    total = 0
    start = time.monotonic()
    while time.monotonic() - start < seconds:
        sock.sendall(payload)
        total += len(payload)
    sock.shutdown(socket.SHUT_WR)
    try:
        sock.recv(1024)
    except OSError:
        pass
    elapsed = time.monotonic() - start
    sock.close()
    print(f"bytes={total} seconds={elapsed:.6f} mbit={total * 8 / max(elapsed, 1e-9) / 1e6:.2f}", flush=True)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--server", action="store_true")
    parser.add_argument("--client", action="store_true")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=5201)
    parser.add_argument("--seconds", type=float, default=3.0)
    args = parser.parse_args()
    if args.server:
        run_server(args.port)
    elif args.client:
        run_client(args.host, args.port, args.seconds)
    else:
        parser.error("choose --server or --client")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
