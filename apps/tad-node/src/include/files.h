/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_FILES_H
#define TAD_FILES_H

/*
 * Files between a node and a control plane that share no directories
 * (TAD_FILES=remote, docs/protocol.md 3.5), over HTTP next to the control
 * channel. Without TAD_FILES=remote nothing here does anything.
 *
 * The owner's sounds: the control plane lists them (node.configure), a
 * thread loads what is missing or different into <cache dir>/sounds and
 * deletes what is not listed. A call never waits for that.
 *
 * Messages and recordings of rooms: the recordings directory is the queue.
 * One is complete when its .json is there; another thread sends the .wav,
 * then the .json, the oldest first, and deletes both only when the control
 * plane has said that it has them. Nothing else has to be remembered.
 */

#include <cJSON.h>
#include <pj/types.h>

/* How loading the sounds went: {"files": n, "missing": [{"file", "error"}]}.
 * Called on a thread of ours; takes over data. */
typedef void (*files_report_t)(cJSON *data);

/* 0 on success, or when there is nothing to do; -1, logged, when the cache
 * directory cannot be written. */
int  files_start(files_report_t report);
void files_stop(void);

/* Is there a control plane to ask? After a loss it starts again at once. */
void files_online(pj_bool_t online);

/* The sounds of node.configure. files_check() says what is wrong with them
 * in err and returns -1, or 0; files_want() takes a list that is right. */
int  files_check(const cJSON *list, char *err, size_t errlen);
void files_want(const cJSON *list);

/* The directory with the loaded sounds, "" if there is none. */
const char *files_sounds_dir(void);

/* A relative name that stays where it is: no part is empty or begins with a
 * dot. */
pj_bool_t files_name_ok(const char *name);

/* A message or the recording of a room is complete. */
void files_recorded(void);

/* How many of them are still here. */
unsigned files_waiting(void);

/* How many messages a mailbox has at the control plane: node.mailboxes,
 * which files_mailboxes() takes, and those sent since. */
unsigned files_in_mailbox(const char *mailbox);
int  files_mailboxes(const cJSON *counts);

#endif /* TAD_FILES_H */
