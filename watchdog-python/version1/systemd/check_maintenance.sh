#!/bin/bash

if [ -f /tmp/maintenance ]; then
    echo "maintenance mode"
    exit 1
fi