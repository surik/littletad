/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* See http.h. */
#include <string.h>

#include "http.h"

#define CONNECT_TIMEOUT 8000        /* ms: name, TCP and TLS */

CURL *http_new(const char *url, const char *ca)
{
    CURL *c = curl_easy_init();

    if (c == NULL)
        return NULL;
    curl_easy_setopt(c, CURLOPT_URL, url);
    /* of use to the WebSocket: HTTP/2 has no Upgrade */
    curl_easy_setopt(c, CURLOPT_HTTP_VERSION, (long)CURL_HTTP_VERSION_1_1);
    curl_easy_setopt(c, CURLOPT_NOSIGNAL, 1L);
    curl_easy_setopt(c, CURLOPT_CONNECTTIMEOUT_MS, (long)CONNECT_TIMEOUT);
    if (strncmp(url, "https:", 6) != 0) /* a proxy of the environment is for
                                         * the way out */
        curl_easy_setopt(c, CURLOPT_PROXY, "");
    curl_easy_setopt(c, CURLOPT_SSL_VERIFYPEER, 1L);
    curl_easy_setopt(c, CURLOPT_SSL_VERIFYHOST, 2L);
    curl_easy_setopt(c, CURLOPT_SSLVERSION, (long)CURL_SSLVERSION_TLSv1_2);
    if (ca && ca[0]) {  /* in place of the system's, not besides them */
        curl_easy_setopt(c, CURLOPT_CAINFO, ca);
        curl_easy_setopt(c, CURLOPT_CAPATH, NULL);
    }
    return c;
}
