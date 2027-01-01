#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# The voice prompts of the demo scenarios (demo/*.json) in English, German
# or Russian, as 8 kHz 16-bit mono WAV. The one place the prompt texts
# live: demo/run.sh, the image builds and
# deploy/all-in-one/run-local.sh use it.
#
#   demo/make-sounds.sh [OUT_DIR]                   # default: demo/sounds, English
#   PROMPT_LANG=de demo/make-sounds.sh              # en (default), de or ru
#
# Engine: macOS `say` when it is there (voices Samantha, Anna, Milena;
# VOICE=... for another from `say -v '?'`), otherwise espeak-ng with sox
# (as in the build of the demo node). ENGINE=say or ENGINE=espeak picks one.
# ENGINE=piper, with sox: Piper's program (PIPER, default piper_exe) and its
# voices in the directory PIPER_VOICES, as in deploy/all-in-one/prompts.Dockerfile.
# OUT_DIR/.lang records the language, so callers can tell when to remake.
set -euo pipefail
out="${1:-$(cd "$(dirname "$0")" && pwd)/sounds}"
lang="${PROMPT_LANG:-en}"

engine="${ENGINE:-}"
if [ -z "$engine" ]; then
  if command -v say >/dev/null 2>&1; then engine=say; else engine=espeak; fi
fi
case "$lang" in
  en) say_voice=Samantha espeak_voice=en-us piper_voice=en_US-ljspeech-medium ;;
  de) say_voice=Anna     espeak_voice=de    piper_voice=de_DE-thorsten-medium ;;
  ru) say_voice=Milena   espeak_voice=ru    piper_voice=ru_RU-denis-medium ;;
  *) echo "PROMPT_LANG must be en, de or ru" >&2; exit 2 ;;
esac
voice="${VOICE:-$say_voice}"
mkdir -p "$out"

# prompt NAME SILENCE_S TEXT: the text, then that many seconds of silence
prompt() {
  case "$engine" in
    say)
      say -v "$voice" -o "$out/$1.wav" --file-format=WAVE --data-format=LEI16@8000 \
        "$3 [[slnc $(( $2 * 1000 ))]]" ;;
    espeak)
      espeak-ng -v "$espeak_voice" -s 150 -w "$out/$1.raw.wav" "$3"
      sox "$out/$1.raw.wav" -r 8000 -b 16 -c 1 "$out/$1.wav" pad 0 "$2"
      rm "$out/$1.raw.wav" ;;
    piper)
      "${PIPER:-piper_exe}" --model "${PIPER_VOICES:?}/${VOICE:-$piper_voice}.onnx" \
        --output_file "$out/$1.raw.wav" <<<"$3" >/dev/null
      sox "$out/$1.raw.wav" -b 16 -c 1 "$out/$1.wav" gain -n -3 rate 8000 pad 0 "$2"
      rm "$out/$1.raw.wav" ;;
    *) echo "ENGINE must be say, espeak or piper" >&2; exit 2 ;;
  esac
}

case "$lang" in
en)
  prompt menu      3 "LittleTAD demo. Press 1 to talk to the operator. Press 2 to join the conference. Press 3 for our opening hours. Press 4 to leave a message. Press 5 to hear our line after hours. Press 0 to end the call."
  prompt short_menu 3 "Press 1 to join the conference. Press 2 to leave a message."
  prompt open      0 "We are open now. Our opening hours are Monday to Friday, nine to six."
  prompt closed    0 "We are closed now. Our opening hours are Monday to Friday, nine to six."
  prompt welcome   0 "Hello, and thank you for calling. One moment please, we are connecting you."
  prompt after_hours 0 "Hello. You are calling outside our opening hours, Monday to Friday, nine to six. Please leave a message after the tone, and we will call you back."
  prompt holiday   0 "Hello. We are closed today for the public holiday. Please leave a message after the tone, and we will call you back."
  prompt wrong     0 "Invalid choice."
  prompt bye       0 "Goodbye."
  prompt enter_pin 3 "Enter the conference PIN."
  prompt pin_wrong 0 "Wrong PIN."
  prompt joined    0 "You are in the conference."
  prompt wait_host 0 "The host is not here yet. Please hold the line. If you are the host, enter your PIN."
  prompt room_recorded 0 "This conference is being recorded. If you do not agree, please hang up now."
  prompt room_full 0 "The conference is full. Goodbye."
  prompt greeting  0 "Hello. Nobody can take your call right now. Please leave a message after the tone, and hang up or press the hash key when you are done."
  prompt thanks    0 "Thank you. Your message has been saved. Goodbye."
  prompt mailbox_full 0 "Sorry, the mailbox is full. Please call again later. Goodbye."
  prompt bot       2 "This is a test participant of the conference. One, two, three, four, five."
  ;;
de)
  prompt menu      3 "LittleTAD Demo. Drücken Sie 1, um mit der Zentrale zu sprechen. Drücken Sie 2, um an der Konferenz teilzunehmen. Drücken Sie 3 für unsere Öffnungszeiten. Drücken Sie 4, um eine Nachricht zu hinterlassen. Drücken Sie 5, um unsere Ansage außerhalb der Öffnungszeiten zu hören. Drücken Sie 0, um das Gespräch zu beenden."
  prompt short_menu 3 "Drücken Sie 1, um an der Konferenz teilzunehmen. Drücken Sie 2, um eine Nachricht zu hinterlassen."
  prompt open      0 "Wir haben gerade geöffnet. Unsere Öffnungszeiten sind Montag bis Freitag von neun bis achtzehn Uhr."
  prompt closed    0 "Wir haben gerade geschlossen. Unsere Öffnungszeiten sind Montag bis Freitag von neun bis achtzehn Uhr."
  prompt welcome   0 "Guten Tag und vielen Dank für Ihren Anruf. Einen Moment bitte, wir verbinden Sie."
  prompt after_hours 0 "Guten Tag. Sie rufen außerhalb unserer Öffnungszeiten an. Wir sind Montag bis Freitag von neun bis achtzehn Uhr für Sie da. Bitte sprechen Sie nach dem Ton, wir rufen Sie zurück."
  prompt holiday   0 "Guten Tag. Wegen des Feiertags haben wir heute geschlossen. Bitte sprechen Sie nach dem Ton, wir rufen Sie zurück."
  prompt wrong     0 "Ungültige Auswahl."
  prompt bye       0 "Auf Wiederhören."
  prompt enter_pin 3 "Bitte geben Sie die Konferenz-PIN ein."
  prompt pin_wrong 0 "Falsche PIN."
  prompt joined    0 "Sie sind jetzt in der Konferenz."
  prompt wait_host 0 "Der Gastgeber ist noch nicht da. Bitte bleiben Sie am Apparat. Wenn Sie der Gastgeber sind, geben Sie Ihre PIN ein."
  prompt room_recorded 0 "Diese Konferenz wird aufgezeichnet. Wenn Sie nicht einverstanden sind, legen Sie bitte jetzt auf."
  prompt room_full 0 "Die Konferenz ist voll. Auf Wiederhören."
  prompt greeting  0 "Guten Tag. Im Moment kann niemand Ihren Anruf annehmen. Bitte sprechen Sie nach dem Ton, und legen Sie danach auf oder drücken Sie die Rautetaste."
  prompt thanks    0 "Vielen Dank. Ihre Nachricht wurde gespeichert. Auf Wiederhören."
  prompt mailbox_full 0 "Der Anrufbeantworter ist leider voll. Bitte rufen Sie später noch einmal an. Auf Wiederhören."
  prompt bot       2 "Hier spricht ein Testteilnehmer der Konferenz. Eins, zwei, drei, vier, fünf."
  ;;
ru)
  prompt menu      3 "Демонстрация LittleTAD. Нажмите 1, чтобы поговорить с оператором. Нажмите 2, чтобы войти в конференцию. Нажмите 3, чтобы узнать часы работы. Нажмите 4, чтобы оставить сообщение. Нажмите 5, чтобы услышать, как линия отвечает в нерабочее время. Нажмите 0, чтобы завершить звонок."
  prompt short_menu 3 "Нажмите 1, чтобы войти в конференцию. Нажмите 2, чтобы оставить сообщение."
  prompt open      0 "Сейчас мы работаем. Часы работы: с понедельника по пятницу, с девяти до восемнадцати."
  prompt closed    0 "Сейчас мы закрыты. Часы работы: с понедельника по пятницу, с девяти до восемнадцати."
  prompt welcome   0 "Здравствуйте, спасибо за звонок. Одну минуту, соединяем вас."
  prompt after_hours 0 "Здравствуйте. Вы звоните в нерабочее время. Мы работаем с понедельника по пятницу, с девяти до восемнадцати. Оставьте сообщение после сигнала, и мы вам перезвоним."
  prompt holiday   0 "Здравствуйте. Сегодня праздничный день, и мы не работаем. Оставьте сообщение после сигнала, и мы вам перезвоним."
  prompt wrong     0 "Неверный выбор."
  prompt bye       0 "До свидания."
  prompt enter_pin 3 "Введите пин-код конференции."
  prompt pin_wrong 0 "Неверный пин-код."
  prompt joined    0 "Вы в конференции."
  prompt wait_host 0 "Ведущий ещё не подключился. Пожалуйста, подождите. Если вы ведущий, введите свой пин-код."
  prompt room_recorded 0 "Эта конференция записывается. Если вы не согласны, пожалуйста, положите трубку."
  prompt room_full 0 "В конференции нет свободных мест. До свидания."
  prompt greeting  0 "Здравствуйте. Сейчас никто не может ответить на ваш звонок. Оставьте сообщение после сигнала, затем положите трубку или нажмите решётку."
  prompt thanks    0 "Спасибо. Ваше сообщение сохранено. До свидания."
  prompt mailbox_full 0 "К сожалению, автоответчик переполнен. Пожалуйста, позвоните позже. До свидания."
  prompt bot       2 "Говорит тестовый участник конференции. Раз, два, три, четыре, пять."
  ;;
esac
# the music for those who wait for the host (make-hold.py)
cp "$(cd "$(dirname "$0")" && pwd)/hold.wav" "$out/hold.wav"
echo "$lang" > "$out/.lang"
echo "prompts in $out ($lang, $engine)"
