"""Render the offline Russian narrator assets with Silero v5_5_ru.

Usage: python scripts/generate_voice.py --model /path/to/v5_5_ru.pt --speaker aidar
PyTorch is needed only to rebuild assets; the Go application uses the WAV files.
"""

import argparse
import array
import hashlib
import json
import wave
from pathlib import Path

import torch


ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / "web" / "ui" / "audio"
RATE = 24_000
NUMBERS = (
    "один", "два", "три", "четыре", "пять", "шесть", "семь", "восемь",
    "девять", "десять", "одиннадцать", "двенадцать", "тринадцать",
    "четырнадцать", "пятнадцать",
)

LINES = {
    "sound_check": "Проверка звука. Если вы слышите эту фразу, голос ведущего работает.",
    "mafia_intro": "Мафия просыпается для знакомства. Посмотрите на свою команду. После знакомства закройте глаза.",
    "discussion": "Начинается общее обсуждение.",
    "runoff_discussion": "Перед повторным голосованием начинается короткое обсуждение.",
    "vote_all": "Все участники голосуют своими пультами. Подтвердите выбранный номер.",
    "night_sleep": "Наступает ночь. Все игроки закрывают глаза.",
    "night_mafia": "Мафия просыпается. Выберите цель и подтвердите решение.",
    "night_doctor": "Доктор просыпается. Выберите игрока для лечения.",
    "night_detective": "Комиссар просыпается. Выберите игрока для проверки.",
    "night_maniac": "Маньяк просыпается. Выберите цель.",
    "night_don": "Дон просыпается. Выберите игрока для проверки.",
    "night_result": "Результат проверки показан на экране. Запомните его.",
    "sleep_mafia": "Мафия засыпает.",
    "sleep_doctor": "Доктор засыпает.",
    "sleep_detective": "Комиссар засыпает.",
    "sleep_maniac": "Маньяк засыпает.",
    "sleep_don": "Дон засыпает.",
    "morning": "Наступило утро.",
    "no_elimination": "Из игры никто не выбыл.",
    "eliminated_many_intro": "Из игры выбыли игроки под следующими номерами:",
    "eliminated_many_end": "Выбывшие больше не участвуют в игре.",
    "outcome_city": "Игра окончена. Победил город.",
    "outcome_mafia": "Игра окончена. Победила мафия.",
    "outcome_maniac": "Игра окончена. Победил маньяк.",
    "outcome_draw_all_dead": "Игра окончена. Все игроки выбыли. Ничья.",
    "outcome_draw_max_days": "Игра окончена. Достигнут предел дней. Ничья.",
    "next_phase": "Этап завершён. Игра продолжается.",
    "technical_pause": "Техническая пауза. Ожидайте возобновления игры.",
    "technical_resume": "Игра продолжается. Внимательно слушайте объявление.",
}

for seat, number in enumerate(NUMBERS, 1):
    LINES[f"number_{seat}"] = number.capitalize() + "."
    LINES[f"speech_{seat}"] = f"Говорит игрок номер {number}."
    LINES[f"nomination_{seat}"] = f"Игрок номер {number}, предложите кандидата или пропустите ход."
    LINES[f"defense_{seat}"] = f"Оправдательная речь. Игрок номер {number}."
    LINES[f"vote_{seat}"] = f"Голосует игрок номер {number}. Выберите кандидата и подтвердите голос."
    LINES[f"farewell_{seat}"] = f"Последнее слово. Игрок номер {number}."
    LINES[f"kamikaze_{seat}"] = f"Камикадзе, игрок номер {number}, выберите, кого забрать с собой."
    LINES[f"eliminated_{seat}"] = f"Из игры выбыл игрок номер {number}."


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--model", type=Path, required=True)
    parser.add_argument("--speaker", choices=("aidar", "baya", "kseniya", "xenia", "eugene"), default="aidar")
    args = parser.parse_args()
    torch.set_num_threads(4)
    model = torch.package.PackageImporter(str(args.model)).load_pickle("tts_models", "model")
    model.to(torch.device("cpu"))
    OUTPUT.mkdir(parents=True, exist_ok=True)
    clips = {}
    for clip_id, text in sorted(LINES.items()):
        samples = model.apply_tts(text=text, speaker=args.speaker, sample_rate=RATE)
        floats = samples.tolist()
        peak = max(abs(value) for value in floats)
        if peak <= 0:
            raise RuntimeError(f"Silent clip: {clip_id}")
        scale = min(1.0, 0.9 / peak)
        pcm = array.array("h", (max(-32768, min(32767, round(value * scale * 32767))) for value in floats))
        file_name = clip_id + ".wav"
        path = OUTPUT / file_name
        with wave.open(str(path), "wb") as output:
            output.setnchannels(1)
            output.setsampwidth(2)
            output.setframerate(RATE)
            output.writeframes(pcm.tobytes())
        clips[clip_id] = {
            "file": file_name,
            "text": text,
            "durationMs": round(1000 * len(pcm) / RATE),
            "sha256": hashlib.sha256(path.read_bytes()).hexdigest(),
        }
        print(f"{clip_id}: {clips[clip_id]['durationMs']} ms", flush=True)
    manifest = {
        "model": "Silero v5_5_ru",
        "speaker": args.speaker,
        "sampleRate": RATE,
        "source": "https://github.com/snakers4/silero-models",
        "license": "CC BY-NC 4.0",
        "clips": clips,
    }
    (OUTPUT / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
