/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_HTTP_H
#define TAD_HTTP_H

#include <curl/curl.h>

/* A libcurl handle for the control plane at an http:// or https:// URL,
 * with what every connection to it needs: the server's certificate and the
 * name in it are checked, against the CAs in the file ca or, if that is NULL
 * or "", the system's. NULL: out of memory. */
CURL *http_new(const char *url, const char *ca);

#endif /* TAD_HTTP_H */
