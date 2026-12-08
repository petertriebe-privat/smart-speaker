"""Make a spoken test utterance as raw s16le 16 kHz mono (for `jarvis ctl inject`).

Uses OpenAI's audio Chat Completions API with the key from local/secrets.json.
Usage: py -3 tools/make_test_speech.py "Wie spät ist es?" out.raw
"""
import array
import base64
import json
import sys
import urllib.request

from make_secrets import OUT as SECRETS


def main():
    text, out = sys.argv[1], sys.argv[2]
    key = json.load(open(SECRETS, encoding='utf-8'))['OPENAI_API_KEY']
    body = json.dumps({
        'model': 'gpt-audio-1.5',
        'modalities': ['text', 'audio'],
        'audio': {'voice': 'ash', 'format': 'pcm16'},
        'store': False,
        'messages': [
            {'role': 'system', 'content': 'Read the user text aloud verbatim in German. Do not answer it.'},
            {'role': 'user', 'content': text},
        ],
    }).encode()
    req = urllib.request.Request('https://api.openai.com/v1/chat/completions', body,
                                 {'Authorization': 'Bearer ' + key, 'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=90) as response:
        choice = json.load(response)['choices'][0]
    if choice.get('finish_reason') != 'stop':
        raise ValueError('The speech generation did not finish')
    pcm24 = array.array('h', base64.b64decode(choice['message']['audio']['data'], validate=True))
    if len(pcm24) < 3:
        raise ValueError('No valid PCM speech audio')
    if sys.byteorder != 'little':
        pcm24.byteswap()
    # 24 kHz -> 16 kHz: two output samples per three input samples (averaged neighbours).
    out16 = array.array('h')
    for i in range(0, len(pcm24) - 2, 3):
        a, b, c = pcm24[i], pcm24[i + 1], pcm24[i + 2]
        out16.append((2 * a + b) // 3)
        out16.append((b + 2 * c) // 3)
    silence = array.array('h', [0] * 16000)  # 1 s before and after: like a real pause
    with open(out, 'wb') as f:
        samples = silence + out16 + silence
        if sys.byteorder != 'little':
            samples.byteswap()
        samples.tofile(f)
    print('%s: %.1f s' % (out, len(out16) / 16000.0))


if __name__ == '__main__':
    main()
