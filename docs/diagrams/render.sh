#!/bin/sh
# Renders every *.svg.in here into <name>-light.svg and <name>-dark.svg: sed fills the C_* colours. Needs nothing else.
set -eu
cd "$(dirname "$0")"
for src in *.svg.in; do
  for theme in light dark; do
    sed -f "$theme.sed" "$src" > "${src%.svg.in}-$theme.svg"
  done
done
