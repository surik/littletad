/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_ACCOUNTS_H
#define TAD_ACCOUNTS_H

/*
 * Accounts the node answers for: those from the configuration file and
 * those the control plane sends in node.configure. Incoming calls are
 * routed to a line of an account by the number they name (SPEC 3.1). An
 * account may register at a registrar; registration state changes are
 * reported to a listener (the remote controller).
 *
 * A call holds its account (account_hold / account_release): an account
 * removed by the control plane stops taking calls at once, but stays
 * valid, with its pjsua account, until its last call has ended.
 *
 * All functions run on pjsua's thread.
 */

#include <pjsua-lib/pjsua.h>

#include "scenario.h"
#include "settings.h"

typedef enum { TAD_DRIVER_SCENARIO, TAD_DRIVER_REMOTE } tad_driver_t;

typedef enum {
    TAD_REG_NONE,            /* no registrar */
    TAD_REG_PENDING,         /* first REGISTER sent */
    TAD_REG_REGISTERED,
    TAD_REG_FAILED,
    TAD_REG_UNREGISTERED,
} tad_reg_state_t;

/* What runs on the calls of a line (account.line[i], as spec.line[i]). */
typedef struct {
    tad_driver_t     driver;
    scenario_t     *scenario;               /* NULL: none */
} tad_line_t;

typedef struct tad_account {
    tad_acc_id_t     id;                     /* control plane id, or the user part */
    tad_name_t       user;                   /* routes incoming calls */
    char            uri[300];               /* sip:user@domain */
    pjsua_acc_id    pj_id;
    pj_bool_t       from_file;
    tad_driver_t     driver;
    /* what the node runs on its own calls (file accounts) or when the
     * control plane is not there; NULL: none. Replaced ones stay in
     * retired (chained by older), for calls still running them, until the
     * account goes. */
    scenario_t     *scenario;               /* an account without lines */
    tad_line_t       line[TAD_LINES_MAX];     /* spec.nlines of them */
    scenario_t     *retired;
    unsigned        file_dtmf;              /* file accounts: dtmf_methods */
    tad_acc_spec_t   spec;                   /* control plane accounts */

    tad_reg_state_t  reg_state;
    int             reg_code;
    unsigned        reg_expires;
    unsigned        reg_failures;           /* since the last success */
    pj_timer_entry  retry_timer;
    pj_uint32_t     reg_addr;               /* where the registrar answered from
                                             * (IPv4, host order); 0: not yet */

    unsigned        lines_live;             /* lines with a scenario slot in use */
    unsigned        refs;                   /* calls holding it */
    pj_bool_t       removed;                /* by the control plane */
    pj_bool_t       unreg_pending;          /* removed, Expires: 0 sent */
    pj_bool_t       delete_queued;
    struct tad_account *next;
} tad_account_t;

/* Registration listener: state changed or its code did. */
typedef void (*tad_reg_listener_t)(const tad_account_t *acc);

/* Load the file's accounts (and their scenarios), and add them to pjsua.
 * rtp: RTP ports and addresses, the same for all accounts.
 * udp/tcp: pjsua transports for registrations (PJSUA_INVALID_ID if not
 * there). -1 with a message on error. */
int  accounts_init(const tad_settings_t *s, const pjsua_transport_config *rtp,
                   pjsua_transport_id udp, pjsua_transport_id tcp,
                   char *err, size_t errlen);
/* Unregister everything (pjsua_destroy waits for the replies). */
void accounts_shutdown(void);

void accounts_set_listener(tad_reg_listener_t fn);

/* pjsua's on_reg_state2, forwarded by the node. */
void accounts_on_reg_state(pjsua_acc_id id, pjsua_reg_info *info);

/* Routing: the line of an account that the call is for, by the number
 * the Request-URI names, else the one the To header names. The strongest
 * match wins: a number, then the longest prefix, then a catch-all line; of
 * equal ones the first in the configuration. An account without lines is
 * one line for its user. NULL, and r untouched, if none. r gets what the
 * call is told (route.called) and what follows a prefix (route.ext). */
tad_account_t *accounts_route(const char *request_user, const char *to_user,
                             tad_route_t *r);
/* The number named, in the form of acc's country code (route.h). */
void account_number(const tad_account_t *acc, const char *text, char *out);
tad_account_t *accounts_find(const char *id);
/* May a call for acc come from this address (allow_from)? */
pj_bool_t account_allows(const tad_account_t *acc, const pj_sockaddr *from);

/* Which DTMF methods an account accepts (TAD_DTMF_*). */
unsigned account_dtmf(const tad_account_t *acc);

void account_hold(tad_account_t *acc);
void account_release(tad_account_t *acc);

/* Do the accounts claim a number, a prefix or the catch-all twice? -1 with
 * a message that names both accounts. */
int accounts_check_lines(const tad_acc_spec_t *const *list, unsigned count,
                         char *err, size_t errlen);

/* node.configure: the full list of control plane accounts. Either all of
 * it is applied (add, modify, remove) or nothing, with a message such as
 * "accounts[1].user: duplicate". The scenarios of the specs that are
 * applied are taken (set to NULL in specs); the caller frees the rest. */
int  accounts_apply(tad_acc_spec_t *specs, unsigned count,
                    char *err, size_t errlen);

/* DTMF methods for control plane accounts (node.configure dtmf_methods). */
void accounts_set_remote_dtmf(unsigned methods);

/* For status and events: "registered", "failed", "unregistered", or NULL
 * while there is nothing to report. */
const char *account_reg_name(const tad_account_t *acc);

/* Iterate over all accounts, removed ones included: NULL starts. */
tad_account_t *accounts_next(tad_account_t *prev);

#endif /* TAD_ACCOUNTS_H */
