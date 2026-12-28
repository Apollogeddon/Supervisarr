#!/usr/bin/env bash
# What a runner needs before the tests.
set -euo pipefail

# The tests open more connections in two minutes than Windows has ports for by default.
if [ "${RUNNER_OS:-}" = Windows ]; then
  netsh int ipv4 set dynamicport tcp start=10000 num=55000
fi
