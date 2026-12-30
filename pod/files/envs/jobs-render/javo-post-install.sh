# What a rendering job needs that conda-forge does not have: playwright-core
# from npm (package-lock.json, no install scripts), Chromium's headless
# shell from Google's Chrome for Testing, and the English voice of Pocket
# TTS from Hugging Face. Each file is fetched from an address that names its
# version or revision and is checked against its sha256; DEPENDENCIES.md
# records them. internal/pixienv runs this file in the activated
# environment, once per lockfile, so a job fetches nothing.
#
# It leaves in the environment:
#   bin/chromium                 the shell, with the environment's libraries
#   share/tapas-voice/           the voice: voice.yaml (Pocket TTS's config),
#                                its model, its tokenizer and jane.safetensors
#   node_modules/playwright-core beside this file, linked at lib/node_modules
set -euo pipefail

npm ci --ignore-scripts --omit=dev --no-audit --no-fund --no-update-notifier --cache "$PWD/.npm-cache"
rm -rf .npm-cache
mkdir -p "$CONDA_PREFIX/lib/node_modules"
ln -sfn "$PWD/node_modules/playwright-core" "$CONDA_PREFIX/lib/node_modules/playwright-core"

# fetch SHA256 URL FILE: FILE is URL's content, or the install fails.
fetch() {
  echo "Fetching $2"
  curl -fsSL --proto '=https' --proto-redir '=https' --retry 5 --retry-all-errors --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$3" "$2"
  # Not sha256sum -c: a machine's own sha256sum may be the platform's
  # stand-in, which only prints (internal/executor/process).
  [ "$(sha256sum "$3" | cut -d ' ' -f 1)" = "$1" ] || {
    echo "$2 is not the file DEPENDENCIES.md records" >&2
    exit 1
  }
}

chrome=160.0.8195.19 # the browser playwright-core 1.66.0 is made for
case $(uname -m) in
x86_64) arch=linux64 sum=0809928b7d89fff5fbb0f135afd93b950be8d4260631eda83f9ab7bda23e5e2b ;;
aarch64) arch=linux-arm64 sum=ed459b696ed0f854e19facbd7f231b2282f1d707fe0c48d153e8ba4e872c846b ;;
*) echo "no Chromium for $(uname -m)" >&2 && exit 1 ;;
esac
fetch "$sum" "https://storage.googleapis.com/chrome-for-testing-public/$chrome/$arch/chrome-headless-shell-$arch.zip" chromium.zip
python -m zipfile -e chromium.zip "$CONDA_PREFIX/share"
rm chromium.zip
mv "$CONDA_PREFIX/share/chrome-headless-shell-$arch" "$CONDA_PREFIX/share/tapas-chromium"
chmod 755 "$CONDA_PREFIX/share/tapas-chromium/chrome-headless-shell"
# Chromium's own sandbox needs user namespaces, which the pods' seccomp
# profile refuses: the pod is the sandbox (no root, no capabilities). A pod's
# /dev/shm is 64 MiB, too small for a page's pictures, so /tmp is used.
cat >"$CONDA_PREFIX/bin/chromium" <<EOF
#!/bin/sh
export LD_LIBRARY_PATH="$CONDA_PREFIX/lib" FONTCONFIG_FILE="$CONDA_PREFIX/etc/fonts/fonts.conf"
exec "$CONDA_PREFIX/share/tapas-chromium/chrome-headless-shell" --no-sandbox --disable-dev-shm-usage "\$@"
EOF
chmod 755 "$CONDA_PREFIX/bin/chromium"

voice=$CONDA_PREFIX/share/tapas-voice
mkdir -p "$voice"
hub=https://huggingface.co/kyutai/pocket-tts-without-voice-cloning/resolve
model=$hub/a7056f505a4a8ca72d8b5fb1440071d6f1a35739/languages/english
fetch 4c56cbd171c63e8a26ea61f5d48b8a0cd8f3c51f4652c0ab9a19bfcced8c931d "$model/model.safetensors" "$voice/model.safetensors"
fetch f802b7b0ce91578dc5448e1cdf4827695e64a34cc6b2f95989dc335082522887 "$model/embeddings/jane.safetensors" "$voice/jane.safetensors"
fetch f498428e1eafee50492f7be13dc9bfafcfc12e508cd0eb1b01c92ecd5d8c6687 \
  "$hub/00eac05ed3d16bdc3f6b5d598874019c34a89214/languages/english/tokenizer.json" "$voice/tokenizer.json"
# Pocket TTS's own config of this model, its files read from here.
python - "$voice" <<'EOF'
import importlib.util, pathlib, sys
import yaml
voice = pathlib.Path(sys.argv[1])
config = yaml.safe_load((pathlib.Path(importlib.util.find_spec("pocket_tts").origin).parent / "config" / "english.yaml").read_text())
config["weights_path"] = str(voice / "model.safetensors")
del config["weights_path_without_voice_cloning"]
config["flow_lm"]["lookup_table"]["tokenizer_path"] = str(voice / "tokenizer.json")
(voice / "voice.yaml").write_text(yaml.safe_dump(config))
EOF
