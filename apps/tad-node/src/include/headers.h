/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_HEADERS_H
#define TAD_HEADERS_H

/*
 * SIP header values by name.
 */

#include <pjsip.h>

/* The value of the first header called name (case-insensitive), trimmed,
 * into out. 0 if there is none or it does not fit; 1 otherwise. */
int sip_header(const pjsip_msg *msg, const char *name, char *out,
               size_t size);

#endif /* TAD_HEADERS_H */
