"""Says each line of a film with Pocket TTS, on the CPU, with the voice the
environment installed. Reads [{"text": ..., "file": ...}] on stdin and writes
each line as a 24 kHz mono WAV; a line whose file is there is left."""

import json
import pathlib
import sys
import wave

import torch
from pocket_tts import TTSModel

VOICE = pathlib.Path(sys.prefix, "share", "tapas-voice")


def spoken(model, state, text):
    """The line's samples. Now and then a voice model stumbles, and says a
    line far too fast or goes on after it: then it says it again."""
    words = len(text.split())
    for seed in range(4):
        torch.manual_seed(seed)
        audio = model.generate_audio(state, text)
        pace = words / (len(audio) / model.sample_rate)
        if words < 4 or 1.4 < pace < 4.5:
            break
    return audio


lines = [x for x in json.load(sys.stdin) if not pathlib.Path(x["file"]).exists()]
if lines:
    model = TTSModel.load_model(config=VOICE / "voice.yaml")
    state = model.get_state_for_audio_prompt(VOICE / "jane.safetensors")
    for x in lines:
        samples = (spoken(model, state, x["text"]).clamp(-1, 1) * 32767).short().numpy()
        with wave.open(x["file"], "wb") as f:
            f.setnchannels(1)
            f.setsampwidth(2)
            f.setframerate(model.sample_rate)
            f.writeframes(samples.tobytes())
