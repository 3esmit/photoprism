#!/usr/bin/env bash
# Install the local similarity worker and native extractors inside the PhotoPrism image.
set -euo pipefail

prefix=/opt/photoprism/similarity
sources=$(mktemp -d)
trap 'rm -rf -- "$sources"' EXIT
jobs=${BUILD_JOBS:-2}
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends build-essential cmake pkg-config curl ca-certificates git python3-venv python3-dev \
    ffmpeg libchromaprint-tools tesseract-ocr tesseract-ocr-eng tesseract-ocr-por \
    libpng-dev libjpeg-dev libtiff-dev zlib1g-dev libsndfile1-dev libsamplerate0-dev libvorbis-dev libogg-dev \
    libavcodec-dev libavformat-dev libavutil-dev libswscale-dev libssl-dev libprotobuf-dev protobuf-compiler \
    libboost-filesystem-dev libboost-thread-dev libboost-program-options-dev

# checkout downloads only the pinned source revision.
checkout() {
    git init -q "$sources/$1"
    git -C "$sources/$1" fetch -q --depth 1 "https://github.com/$2.git" "$3"
    git -C "$sources/$1" checkout -q --detach FETCH_HEAD
    install -d "$prefix/licenses/$1"
    find "$sources/$1" -maxdepth 1 -type f \( -iname 'LICENSE*' -o -iname 'COPYING*' -o -iname 'NOTICE*' \) -exec cp {} "$prefix/licenses/$1/" \;
}

python3 -m venv "$prefix"
"$prefix/bin/pip" install --no-cache-dir -r "$(dirname "$0")/similarity/requirements.txt"

checkout audfprint dpwe/audfprint cb03ba99feafd41b8874307f0f4e808a6ce34362
mkdir -p "$prefix/audfprint"
cp "$sources"/audfprint/*.py "$sources/audfprint/LICENSE" "$prefix/audfprint/"
site=$("$prefix/bin/python" -c 'import sysconfig; print(sysconfig.get_path("purelib"))')
printf '%s\n' "$prefix/audfprint" > "$site/audfprint.pth"

checkout phash aetilius/pHash e5bdad184f88c6d0e43f188c634b5e2e10ab7779
cmake -S "$sources/phash" -B "$sources/ph-build" -DCMAKE_POLICY_VERSION_MINIMUM=3.5 -DWITH_AUDIO_HASH=ON -DWITH_VIDEO_HASH=ON -DWITH_HEIF=OFF
cmake --build "$sources/ph-build" --target pHash -j "$jobs"
cmake --install "$sources/ph-build"
ldconfig

checkout tmk facebook/ThreatExchange 6f969578753cb3b772f2cf0005584d7c90beac16
make -C "$sources/tmk/tmk/cpp" -j "$jobs" tmk-hash-video tmk-two-level-score
install "$sources"/tmk/tmk/cpp/{tmk-hash-video,tmk-two-level-score} /usr/local/bin/

checkout sdhash sdhash/sdhash b9eff63e4e5867e910f41fd69032bbb1c94a2a5e
(
    cd "$sources/sdhash"
    protoc --cpp_out=sdbf blooms.proto
    # Use the compiler's portable popcount instead of the upstream x86 intrinsics.
    sed -i 's@#include <smmintrin.h>@#define _mm_popcnt_u64 __builtin_popcountll@' sdbf/{bf_utils,bloom_filter}.cc
    sed -i 's/local_cpuid(1,a,b,c,d);/c = (1u << 23);/' sdbf/sdbf_conf.cc
    make -j "$jobs" stream 'CFLAGS=-fPIC -std=gnu++14 -fopenmp -O2 -fno-strict-aliasing' \
        'LDFLAGS=-fopenmp -lboost_filesystem -lboost_program_options -lm -lcrypto -lboost_thread -lpthread -lprotobuf'
    install sdhash /usr/local/bin/
)

checkout whisper ggml-org/whisper.cpp 2eeeba56e9edd762b4b38467bab96c2517163158
cmake -S "$sources/whisper" -B "$sources/wh-build" -DCMAKE_POLICY_VERSION_MINIMUM=3.5 -DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF -DWHISPER_BUILD_TESTS=OFF
cmake --build "$sources/wh-build" --target whisper-cli -j "$jobs"
install "$sources/wh-build/bin/whisper-cli" /usr/local/bin/
curl --fail --show-error --silent --location --retry 3 -o "$sources/model.bin" https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.bin
echo "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe  $sources/model.bin" | sha256sum -c -
install -m 0644 "$sources/model.bin" "$prefix/ggml-base.bin"

sha256sum "$0" "$(dirname "$0")/similarity/requirements.txt" > "$prefix/runtime.sha256"
