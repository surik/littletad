/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Log format: pjlib's text lines, or one JSON object per line. */
#ifndef TAD_LOG_H
#define TAD_LOG_H

#include <stdio.h>

enum { TAD_LOG_TEXT, TAD_LOG_JSON };

/* "text" or "json" to TAD_LOG_*; -1 for anything else. */
int tad_log_format(const char *name);

/* Use the format for everything pjlib logs from now on (pjsua_init sets
 * the writer again: pass tad_log_writer() as its log callback). */
void tad_log_use(int format);

/* The writer of the format in use; NULL for pjlib's own. */
void (*tad_log_writer(void))(int level, const char *data, int len);

/* One JSON line to f for a pjlib log message: data is what pjlib made of
 * it with only the sender as decoration (tad_log_use sets that). The time
 * is now, in UTC. Streamed under the file's lock, not built in a buffer:
 * pjlib threads have small stacks. For the writer and the tests. */
void tad_log_json_write(FILE *f, int level, const char *data, int len);

#endif
