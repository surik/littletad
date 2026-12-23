/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_VOICEMAIL_H
#define TAD_VOICEMAIL_H

/*
 * Messages callers leave (the scenario's record block). A message is the
 * caller's voice alone, without the prompts:
 *
 *   <recordings dir>/voicemail/<mailbox>/<id>.wav
 *   <recordings dir>/voicemail/<mailbox>/<id>.json   who called, when, how long
 *
 * The .json is written last, so a message is there when its .json is. The
 * files are the whole store: whoever shows the messages reads the
 * directory, and nothing is lost while the control plane is away.
 */

#include "session.h"

#define VOICEMAIL_LISTEN_MS 20

/* Does the mailbox hold max messages or more? */
pj_bool_t voicemail_full(const char *mailbox, unsigned max);

/* Record the A leg from now on. 0 on success. */
int voicemail_start(tad_session_t *s, const char *mailbox, unsigned min_s);

/* Look at the caller's level; call it every VOICEMAIL_LISTEN_MS, which is a
 * frame: a short word is only a few of them. Tells for how long the
 * recording has been running and the caller silent. */
void voicemail_listen(tad_session_t *s, unsigned *running_ms,
                      unsigned *silent_ms);

/* The A leg has a new conference port (re-INVITE): go on recording it. */
void voicemail_media(tad_session_t *s);

/* Stop. PJ_TRUE if there is a message; one in which nobody spoke, or for
 * less than min_s, is thrown away. Nothing happens if none is recorded. */
pj_bool_t voicemail_stop(tad_session_t *s);

#endif /* TAD_VOICEMAIL_H */
