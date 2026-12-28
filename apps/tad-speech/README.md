# tad-speech

Turns text into speech, for sounds without your own voice. The control plane's
page uses it ("From text"); it is optional, and calls do not need it: what it
makes is saved as a sound file like any other. How to run it with the stack:
[deploy/all-in-one](../../deploy/all-in-one/README.md#speech-from-text).

It is a small HTTP server in Go that runs the program of
[Piper](https://github.com/OHF-Voice/piper1-gpl) (GPL-3.0-or-later) for each
text, one at a time. Between two texts nothing but the server is in memory.
A text whose answer nobody waits for is given up.

```bash
docker build -t tad-speech apps/tad-speech      # builds Piper: some minutes
docker run --rm -v voices:/usr/share/littletad/voices tad-speech -get en
docker run --rm -v voices:/usr/share/littletad/voices -p 127.0.0.1:8090:8090 tad-speech
curl 127.0.0.1:8090/voices
curl -o hello.wav -d '{"text": "Hello.", "voice": "en_US-ljspeech-medium", "pace": 1}' 127.0.0.1:8090/speak
```

`pace` is 0.5 (slow) to 2. The answer is WAV, 16 bit mono, at the rate of the voice
(22050 Hz). There is no password and no limit on who may ask: do not publish
the port. The log (`TAD_LOG_FORMAT`: `text` or `json`) has the length of a
text, not the text.

## Voices

| Voice | Language | Recordings |
|---|---|---|
| `en_US-ljspeech-medium`, `en_US-norman-medium` | English | public domain |
| `de_DE-thorsten-medium` | German | CC0 |
| `ru_RU-denis-medium` | Russian | CC0 |
| `ru_RU-dmitri-medium` | Russian | CC0; made from a voice that learned from the [Hi-Fi TTS dataset](https://www.openslr.org/109/) by NVIDIA (CC BY 4.0) |

The first of each language also speaks the prompts that come with an
installation ([prompts.Dockerfile](../../deploy/all-in-one/prompts.Dockerfile)).

They are not in the image. `-get`, with languages (`en`, `de`, `ru`) or names and commas
between them, loads those that are missing from
[piper-voices](https://huggingface.co/rhasspy/piper-voices) into
`/usr/share/littletad/voices` and exits: 60 MB each, checked against the SHA-256 in
[get.go](get.go), with the `MODEL_CARD` that says where the voice comes from. The server
itself needs no internet. Other voices work too, in any language that Piper has;
put them into that directory:
`NAME.onnx` and `NAME.onnx.json` from
[piper-voices](https://huggingface.co/rhasspy/piper-voices). Many of those are
not free: read the `MODEL_CARD`, also of the voice they were made from.

## Test

```bash
cd apps/tad-speech && go test ./...             # without Piper
SPEECH=1 tests/all-in-one/run.sh -k "speech or text"   # with it, in the stack
```
