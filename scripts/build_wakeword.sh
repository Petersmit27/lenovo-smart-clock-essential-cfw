#!/usr/bin/env bash
# Build the wake word helper for the clock and pack it with its models as build/clockd-wakeword.tar.gz.
# Fetches pinned versions of TensorFlow Lite Micro (Espressif's esp-tflite-micro), the microWakeWord feature front end and the Okay Nabu and Hey Jarvis models, checks their SHA-256, and builds a static 32-bit ARM binary with Ubuntu's cross compiler (apt install g++-arm-linux-gnueabihf).
# Usage: scripts/build_wakeword.sh
set -euo pipefail

cd "$(dirname "$0")/.."

tflm_commit=78e5532e682d3863a3c2985c3a74eed0a9ebaa61 # esp-tflite-micro v1.3.3.1, the version ESPHome 2026.11 uses
tflm_sha256=127035c7f862a7332be6dea6bba36d74e650438d08a97d2f24dd0670a99378b4
msf_commit=351c4c69530f5a802da5433581c4863afadf0a00 # esp-micro-speech-features v1.2.3
msf_sha256=bd4a801ed20c84373b7cce149b2ae7dc8978ca487dbc742373e83dc1f9dddc0c
models_commit=40ff33f57f8fc6ad71a75ef085abbf742495b225 # esphome/micro-wake-word-models, for hey_jarvis
okay_nabu_release=okay_nabu_20241226.3 # kahrendt/microWakeWord release, the Okay Nabu of the Home Assistant Voice PE
mww_commit=4665173cd35f1cff9a61e06fc427f124766c488e # kahrendt/microWakeWord at that release's tag
models=(
    "https://github.com/kahrendt/microWakeWord/releases/download/$okay_nabu_release/okay_nabu.json okay_nabu.json f8026e2ce93a0855ca23483036fd2d74ee924a2588d9ea6a6c6c7478fbf4be57"
    "https://github.com/kahrendt/microWakeWord/releases/download/$okay_nabu_release/okay_nabu.tflite okay_nabu.tflite d89128c4d16a72de429119fb2254ce46649553c2a24f5dd840175c80d7b9d094"
    "https://raw.githubusercontent.com/kahrendt/microWakeWord/$mww_commit/LICENSE microWakeWord-LICENSE c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4"
    "https://raw.githubusercontent.com/esphome/micro-wake-word-models/$models_commit/models/v2/hey_jarvis.json hey_jarvis.json b153867d818675d8abcc9dace474afe7f83551ae0d5a9b1d71a98681320185af"
    "https://raw.githubusercontent.com/esphome/micro-wake-word-models/$models_commit/models/v2/hey_jarvis.tflite hey_jarvis.tflite 21a7976add39ee24ec96c63d96b7aaa18e24d1d9824b963e451da8feb4b78b77"
    "https://raw.githubusercontent.com/esphome/micro-wake-word-models/$models_commit/LICENSE LICENSE c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4"
    "https://raw.githubusercontent.com/esphome/micro-wake-word-models/$models_commit/NOTICE NOTICE bf6c416d88749af557faecbaf874861c6a808c5d45f4c28a2e25f9f613ce91ad"
)

cxx=arm-linux-gnueabihf-g++
cc=arm-linux-gnueabihf-gcc
for tool in curl sha256sum tar $cxx $cc arm-linux-gnueabihf-strip; do
    command -v $tool >/dev/null || { echo "$tool is missing" >&2; exit 1; }
done

build=build/wakeword
mkdir -p $build/download $build/obj

fetch() { # url file sha256
    local file=$build/download/$2
    if ! [[ -f $file ]] || ! echo "$3  $file" | sha256sum -c --status; then
        curl -fsSL -o "$file.part" "$1"
        echo "$3  $file.part" | sha256sum -c --status || { rm -f "$file.part"; echo "$1: SHA-256 differs from $3" >&2; exit 1; }
        mv "$file.part" "$file"
    fi
}

fetch https://github.com/espressif/esp-tflite-micro/archive/$tflm_commit.tar.gz tflm.tar.gz $tflm_sha256
fetch https://github.com/esphome-libs/esp-micro-speech-features/archive/$msf_commit.tar.gz msf.tar.gz $msf_sha256
for entry in "${models[@]}"; do
    read -r url name sum <<<"$entry"
    fetch "$url" "models-$name" "$sum"
done

src=$build/src
if ! [[ -f $src/done-$tflm_commit-$msf_commit ]]; then
    rm -rf $src
    mkdir -p $src
    tar -xzf $build/download/tflm.tar.gz -C $src
    tar -xzf $build/download/msf.tar.gz -C $src
    touch $src/done-$tflm_commit-$msf_commit
fi
tf=$src/esp-tflite-micro-$tflm_commit
msf=$src/esp-micro-speech-features-$msf_commit
t=$tf/tensorflow/lite

include="-I$tf -I$tf/third_party/gemmlowp -I$tf/third_party/flatbuffers/include -I$tf/third_party/ruy -I$tf/third_party/kissfft -I$msf/include -I$msf/src"
common="-O2 -DTF_LITE_STATIC_MEMORY -DTF_LITE_DISABLE_X86_NEON -mcpu=cortex-a53 -mfpu=neon-fp-armv8 -mfloat-abi=hard -ffunction-sections -fdata-sections -w"
cxxflags="$common -std=gnu++17 -fno-rtti -fno-exceptions -fno-threadsafe-statics"

files=(
    $t/micro/{debug_log,flatbuffer_utils,memory_helpers,micro_allocation_info,micro_allocator,micro_context}.cc
    $t/micro/{micro_interpreter_context,micro_interpreter_graph,micro_interpreter,micro_log,micro_op_resolver}.cc
    $t/micro/{micro_profiler,micro_resource_variable,micro_time,micro_utils,recording_micro_allocator,system_setup}.cc
    $t/micro/tflite_bridge/*.cc $t/micro/kernels/*.cc
    $t/kernels/kernel_util.cc $t/micro/memory_planner/{greedy,linear}_memory_planner.cc
    $t/micro/arena_allocator/{non_persistent_arena_buffer_allocator,persistent_arena_buffer_allocator}.cc
    $t/micro/arena_allocator/{recording_single_arena_buffer_allocator,single_arena_buffer_allocator}.cc
    $t/core/c/common.cc $t/core/api/{flatbuffer_conversions,tensor_utils}.cc
    $t/kernels/internal/{common,quantization_util,portable_tensor_utils,tensor_utils,tensor_ctypes}.cc
    $t/kernels/internal/reference/{portable_tensor_utils,comparisons}.cc
    $tf/tensorflow/compiler/mlir/lite/core/api/error_reporter.cc $tf/tensorflow/compiler/mlir/lite/schema/schema_utils.cc
    $msf/src/*.c wakeword/wakeword.cc
)
objects=()
commands=$build/commands
: >$commands
for f in "${files[@]}"; do
    [[ -f $f ]] || continue
    o=$build/obj/$(echo "$f $cxxflags" | sha256sum | cut -c1-16).o
    objects+=("$o")
    [[ $f == wakeword/* ]] && rm -f "$o"
    [[ -f $o ]] && continue
    case $f in
    *.c) echo "$cc $common $include -c $f -o $o.part && mv $o.part $o" ;;
    *) echo "$cxx $cxxflags $include -c $f -o $o.part && mv $o.part $o" ;;
    esac >>$commands
done
echo "compiling $(wc -l <$commands) files"
xargs -P "$(nproc)" -I{} sh -c '{}' <$commands
$cxx -static -Wl,--gc-sections $common -o $build/wakeword "${objects[@]}" -lm
arm-linux-gnueabihf-strip $build/wakeword

pack=$build/pack
rm -rf $pack
mkdir -p $pack/wakeword-models/licenses
cp $build/wakeword $pack/
for m in okay_nabu hey_jarvis; do
    cp $build/download/models-$m.json $build/download/models-$m.tflite $pack/wakeword-models/
    mv $pack/wakeword-models/models-$m.json $pack/wakeword-models/$m.json
    mv $pack/wakeword-models/models-$m.tflite $pack/wakeword-models/$m.tflite
done
l=$pack/wakeword-models/licenses
cp $build/download/models-LICENSE $l/models-LICENSE
cp $build/download/models-NOTICE $l/models-NOTICE
cp $build/download/models-microWakeWord-LICENSE $l/microWakeWord-LICENSE
cp $tf/LICENSE $l/tflite-micro-LICENSE
cp $tf/third_party/flatbuffers/LICENSE $l/flatbuffers-LICENSE
cp $tf/third_party/gemmlowp/LICENSE $l/gemmlowp-LICENSE
cp $tf/third_party/kissfft/COPYING $l/kissfft-COPYING
cp $msf/LICENSE $l/micro-speech-features-LICENSE
glibc=$(dpkg-query -W -f '${Version}' libc6-dev-armhf-cross 2>/dev/null || echo unknown)
cat >$l/README <<EOF
The wakeword helper is built from wakeword/wakeword.cc of the smart-clock-cfw repository with scripts/build_wakeword.sh, from:
- esp-tflite-micro commit $tflm_commit (Apache-2.0; it includes flatbuffers and gemmlowp, Apache-2.0, ruy, Apache-2.0, and kissfft, BSD-3-Clause)
- esp-micro-speech-features commit $msf_commit (Apache-2.0)
- the GNU C library of Ubuntu's libc6-dev-armhf-cross $glibc, linked statically (LGPL-2.1-or-later; the source is Ubuntu's glibc source package of that version, and the helper can be relinked with scripts/build_wakeword.sh)
The model hey_jarvis is from esphome/micro-wake-word-models commit $models_commit (Apache-2.0, see models-NOTICE).
The model okay_nabu is from the release $okay_nabu_release of kahrendt/microWakeWord, whose repository is under Apache-2.0 (microWakeWord-LICENSE).
EOF
[[ -f /usr/share/common-licenses/LGPL-2.1 ]] && cp /usr/share/common-licenses/LGPL-2.1 $l/glibc-LGPL-2.1

tar -czf build/clockd-wakeword.tar.gz -C $pack --owner=0 --group=0 --sort=name wakeword wakeword-models
ls -l $build/wakeword build/clockd-wakeword.tar.gz
sha256sum build/clockd-wakeword.tar.gz
