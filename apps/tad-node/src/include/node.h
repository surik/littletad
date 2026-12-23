/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_NODE_H
#define TAD_NODE_H

/*
 * The node: pjsua set up from the settings, SIP transports, codecs, the
 * accounts, pjsua's callbacks handed to the call module, the call limit,
 * draining, and a graceful stop on SIGINT/SIGTERM.
 */

#include <pjsua-lib/pjsua.h>

#include "settings.h"

#define TAD_NAME "tad-node"

extern const char tad_version[];

/* Start pjsua with s (copied, see settings()). 0, or -1 after logging why. */
int  node_start(const tad_settings_t *s);

/* Run until SIGINT or SIGTERM. */
void node_run(void);

/* End the calls with BYE, unregister, close the control channel and
 * destroy pjsua. */
void node_stop(void);

/* Calls (A legs) in progress. */
unsigned node_call_count(void);

/* Call limit: starts at max_calls; node_limit_calls() lowers it, never
 * above the start value. */
unsigned node_call_limit(void);
void     node_limit_calls(unsigned max);

/* Stop taking calls (503) and call remote_drained() when the last one has
 * ended, at once if there is none. Cannot be undone. */
void      node_drain(void);
pj_bool_t node_draining(void);

/* Codec preference, as "NAME/RATE" in order; others are disabled.
 * names NULL: back to the file's priorities. Unknown codecs are skipped;
 * -1 if none of them is known. apply false: only check. */
int  node_set_codecs(const char *const *names, unsigned count,
                     pj_bool_t apply, char *err, size_t errlen);

#endif /* TAD_NODE_H */
