#!/bin/sh
# Run with Emscripten 7.0.1. Only the generated WASI reactor is embedded.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
version=2026-06-04
curl --fail --silent --show-error --location --max-time 90 "https://bellard.org/quickjs/quickjs-$version.tar.xz" -o quickjs.tar.xz
echo 'b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a  quickjs.tar.xz' | sha256sum -c -
tar -xf quickjs.tar.xz
cd "quickjs-$version"
emcc -O3 -DNDEBUG -D_GNU_SOURCE "-DCONFIG_VERSION=\"$version\"" -I. \
  "$here/bridge.c" quickjs.c libregexp.c libunicode.c cutils.c dtoa.c \
  -sSTANDALONE_WASM --no-entry -sALLOW_MEMORY_GROWTH -sINITIAL_MEMORY=4194304 \
  -sSTACK_SIZE=1048576 -sERROR_ON_UNDEFINED_SYMBOLS=0 -sFILESYSTEM=0 \
  -sEXPORTED_FUNCTIONS=_qjs_init_argv,_qjs_get_context,_qjs_free_value,_qjs_drain,_qjs_destroy,_js_std_dump_error,_JS_Eval,_JS_ToCStringLen2,_JS_FreeCString,_malloc,_free \
  -o quickjs.wasm
cp quickjs.wasm "$here/../quickjs.wasm"
