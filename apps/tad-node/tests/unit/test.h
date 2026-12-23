/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Tiny test helpers: CHECK keeps going, TEST_MAIN reports and sets the exit code. */
#ifndef TAD_TEST_H
#define TAD_TEST_H

#include <stdio.h>
#include <string.h>

static int test_failures;
static int test_checks;

#define CHECK(cond) do { \
        test_checks++; \
        if (!(cond)) { \
            test_failures++; \
            fprintf(stderr, "%s:%d: CHECK failed: %s\n", __FILE__, __LINE__, #cond); \
        } \
    } while (0)

#define CHECK_STR(a, b) do { \
        const char *a_ = (a), *b_ = (b); \
        test_checks++; \
        if (strcmp(a_, b_) != 0) { \
            test_failures++; \
            fprintf(stderr, "%s:%d: CHECK_STR failed: \"%s\" != \"%s\"\n", \
                    __FILE__, __LINE__, a_, b_); \
        } \
    } while (0)

#define TEST_RESULT() \
    (printf("%d checks, %d failed\n", test_checks, test_failures), \
     test_failures ? 1 : 0)

#endif
