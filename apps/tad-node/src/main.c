/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* tad-node: command line, settings, run. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include <pjlib.h>

#include "log.h"
#include "node.h"
#include "scenario.h"
#include "settings.h"

enum action { RUN, CHECK, ANALYZE, VERSION, HELP };

static const char usage[] =
    "Usage: tad-node [options]\n"
    "\n"
    "  --config=FILE     read settings and accounts from a JSON file\n"
    "  --foreground      run in the foreground (the only mode; may be omitted)\n"
    "  --check           check the settings, FILE and its scenarios, then exit\n"
    "  --analyze=FILE    check one scenario, print its blocks, then exit\n"
    "  --version         print the versions and exit\n"
    "  --help            print this text and exit\n"
    "\n"
    "Settings from the environment override FILE: TAD_SIP_PORT,\n"
    "TAD_SIP_TRANSPORT, TAD_BIND_ADDR, TAD_PUBLIC_ADDR, TAD_RTP_PORTS,\n"
    "TAD_MAX_CALLS, TAD_RECORDINGS_DIR, TAD_SOUNDS_DIR, TAD_LOG_LEVEL,\n"
    "TAD_LOG_FORMAT (text or json), TAD_REG_RETRY_S, and the\n"
    "control plane: TAD_CONTROL_URL, TAD_CONTROL_CA, TAD_NODE_ID,\n"
    "TAD_NODE_TOKEN, TAD_FILES (shared or remote), TAD_CACHE_DIR.\n"
    "Without FILE the node waits for its accounts from the control plane.\n";

static int bad_usage(const char *fmt, const char *arg)
{
    fprintf(stderr, "tad-node: ");
    fprintf(stderr, fmt, arg);
    fprintf(stderr, "\nTry tad-node --help.\n");
    return 2;
}

/* Check one scenario file; print what is wrong, or its blocks. */
static int check_scenario(const char *path, int list_blocks)
{
    char err[512], unreachable[512];
    scenario_t *sc = scenario_load(path, err, sizeof(err));

    if (sc == NULL) {
        printf("%s\n", err);
        return 1;
    }
    if (list_blocks) {
        printf("blocks:");
        for (unsigned i = 0; i < sc->count; i++)
            printf(" %s", sc->blocks[i].id);
        printf("\nstart: %s\n", sc->blocks[sc->start].id);
    }
    if (scenario_unreachable(sc, unreachable, sizeof(unreachable)))
        printf("%s: warning: unreachable blocks: %s\n", path, unreachable);
    scenario_free(sc);
    return 0;
}

static int analyze(const char *path)
{
    int rc = check_scenario(path, 1);

    printf("%s: %s\n", path, rc == 0 ? "OK" : "has errors");
    return rc;
}

/* --check: settings, file, scenarios; no sockets. */
static int check(const tad_settings_t *s)
{
    int bad = 0;

    for (unsigned i = 0; i < s->acc_count; i++) {
        const tad_file_acc_t *f = &s->acc[i];

        if (f->scenario_path[0]) {
            printf("account %s: scenario %s\n", f->spec.id, f->scenario_path);
            bad |= check_scenario(f->scenario_path, 0);
        } else if (f->scenario_json) {
            char why[256];
            scenario_t *sc = scenario_from_json(f->scenario_json, why, sizeof(why));

            printf("account %s: inline scenario\n", f->spec.id);
            if (sc == NULL) {
                printf("account %s: scenario: %s\n", f->spec.id, why);
                bad = 1;
            } else {
                scenario_free(sc);
            }
        } else {
            printf("account %s: no scenario\n", f->spec.id);
        }
    }
    printf("%s\n", bad ? "configuration has errors" : "configuration OK");
    return bad;
}

int main(int argc, char *argv[])
{
    enum action action = RUN;
    const char *config = NULL, *scenario = NULL;
    tad_settings_t s;
    char err[512];
    int rc;

    setvbuf(stdout, NULL, _IOLBF, 0);

    for (int i = 1; i < argc; i++) {
        const char *a = argv[i];

        if (strncmp(a, "--config=", 9) == 0 && a[9])
            config = a + 9;
        else if (strcmp(a, "--foreground") == 0)
            ;
        else if (strcmp(a, "--check") == 0)
            action = CHECK;
        else if (strncmp(a, "--analyze=", 10) == 0 && a[10]) {
            action = ANALYZE;
            scenario = a + 10;
        } else if (strcmp(a, "--version") == 0)
            action = VERSION;
        else if (strcmp(a, "--help") == 0 || strcmp(a, "-h") == 0)
            action = HELP;
        else
            return bad_usage("unknown option %s", a);
    }

    switch (action) {
    case VERSION:
        printf("%s %s (pjproject %s)\n", TAD_NAME, tad_version, pj_get_version());
        return 0;
    case HELP:
        fputs(usage, stdout);
        return 0;
    case ANALYZE:
        return analyze(scenario);
    default:
        break;
    }

    /* pjlib for the logging; pjsua_create() initialises it again */
    pj_log_set_level(2);
    if (pj_init() != PJ_SUCCESS) {
        fprintf(stderr, "tad-node: cannot initialise pjlib\n");
        return 1;
    }
    pj_log_set_level(3);
    /* JSON from the first line, if the environment asks for it */
    if (settings_getenv("TAD_LOG_FORMAT") &&
        tad_log_format(settings_getenv("TAD_LOG_FORMAT")) == TAD_LOG_JSON)
        tad_log_use(TAD_LOG_JSON);
    settings_defaults(&s);
    if (config && settings_read_file(&s, config, err, sizeof(err)) != 0) {
        fprintf(stderr, "tad-node: %s\n", err);
        return 1;
    }
    if (settings_read_env(&s, err, sizeof(err)) != 0) {
        fprintf(stderr, "tad-node: %s\n", err);
        return 1;
    }
    if (action == CHECK)
        return check(&s);
    tad_log_use(s.log_format);

    if (config == NULL && s.control_url[0] == '\0') {
        fprintf(stderr, "tad-node: no accounts: give --config=FILE or "
                "TAD_CONTROL_URL\n");
        return 1;
    }

    rc = node_start(&s);
    if (rc == 0)
        node_run();
    node_stop();
    pj_shutdown();
    return rc == 0 ? 0 : 1;
}
