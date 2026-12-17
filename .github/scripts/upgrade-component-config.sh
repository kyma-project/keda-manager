#!/bin/sh

IMG_VERSION=${IMG_VERSION?"Define IMG_VERSION env"}

# Read IMG_VERSION via strenv() so its value is treated as string data, not
# interpolated into the yq program text (prevents yq-expression injection from
# the release-name workflow input; CWE-94/CWE-78).
yq -i '.images[] |= select((contains("external") or contains("restricted-prod")) | not) |= sub(":.*", ":" + strenv(IMG_VERSION))' component-config.yaml
