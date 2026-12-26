#!/bin/sh
# Run with the matching Asterisk 15.5.0 container's installed headers and gcc.
set -eu
cd /src
test "$(asterisk -V)" = 'Asterisk 15.5.0'
grep -Fx '#define AST_BUILDOPTS "OPTIONAL_API"' /usr/include/asterisk/buildopts.h
for module in res_musiconhold format_h264wait; do
    gcc -O2 -g -std=gnu11 -Wall -Wno-deprecated-declarations -fPIC -shared \
        -Werror=implicit-function-declaration -Werror=incompatible-pointer-types \
        -DK2_CHAN_SIP -D_GNU_SOURCE -DAST_MODULE="\"$module\"" \
        -DAST_MODULE_SELF_SYM=__internal_"${module}"_self \
        -o /out/"$module".so "$module".c
    sha256sum /out/"$module".so
done
