// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package bot

import (
	"context"
	"errors"
	"time"
)

// Messenger is a bot at one messaging service: what a Service needs of
// Telegram, or of another one. Its methods may be called at the same time.
type Messenger interface {
	// Check asks the service who this bot is.
	Check(ctx context.Context) (Me, error)
	// Link opens the chat with the bot and sends it the code; "" if the
	// service has no such links.
	Link(name, code string) string
	// Run reports what people send to the bot until ctx ends, and after each
	// attempt to ask for it whether that worked (nil).
	Run(ctx context.Context, got func(Event), state func(error))

	// Voice sends a voice message (Ogg with Opus) with a text and buttons, and
	// returns its id; Text sends only a text.
	Voice(ctx context.Context, chat string, ogg []byte, length time.Duration, text string, b []Button) (string, error)
	Text(ctx context.Context, chat, text string, b []Button) (string, error)
	// Edit changes the text and the buttons of a message that Voice (voice)
	// or Text has sent.
	Edit(ctx context.Context, chat, id string, voice bool, text string, b []Button) error
	// Delete takes a message out of the chat.
	Delete(ctx context.Context, chat, id string) error
}

// Me is a bot as its service knows it.
type Me struct {
	ID   string // stays the same when the token is changed
	Name string // people find it by
}

// Button is below a message; pressing it gives an Event.
type Button struct{ Text, Press string }

// Event is something a person did in a chat with the bot.
type Event struct {
	Chat string
	Name string // of the person, as they call themselves
	Who  string // @name, if they have one

	Text    string // what they wrote
	Press   string // or the button they pressed,
	Message string // below this message
	Blocked bool   // or that they want nothing of the bot any more
}

// What can go wrong, for errors.Is. All else may work later.
var (
	ErrToken   = errors.New("the service does not know this token")
	ErrBlocked = errors.New("this person has blocked the bot, or is gone")
	ErrRefused = errors.New("refused") // and would be again
	ErrTwice   = errors.New("another program uses this bot")
)

// RetryError is an answer that says when to try again.
type RetryError struct{ After time.Duration }

func (e RetryError) Error() string { return "too many requests, again in " + e.After.String() }
