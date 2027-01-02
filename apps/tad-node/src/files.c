/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Files between node and control plane. See files.h. */
#include <dirent.h>
#include <errno.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include <openssl/evp.h>
#include <pjlib.h>
#include <pjsua-lib/pjsua.h>

#include "files.h"
#include "http.h"
#include "media.h"
#include "session.h"
#include "settings.h"

#define THIS_FILE    "files.c"
#define NAME_LEN     200
#define SOUNDS_MAX   1000
#define RETRY_MIN    10                 /* s */
#define RETRY_MAX    300
#define STALL_S      60                 /* nothing came or went for so long */
#define SCAN_S       60                 /* look for recordings by itself */
#define BUSY_RATE    (1000 * 1000 / 8)  /* bytes/s while there are calls */

typedef struct {
    char         name[NAME_LEN + 1];
    char         sha[65];               /* hex */
    pj_uint64_t  bytes;
} sound_t;

static struct {
    pj_bool_t          running;
    volatile pj_bool_t stop, online;
    files_report_t     report;
    char               dir[300];        /* of the sounds */
    char               base[300];       /* http(s)://host:port/v1/node */
    struct curl_slist *headers;
    pj_pool_t         *pool;
    pj_thread_t       *loader;

    pj_mutex_t        *lock;            /* the list */
    sound_t           *want;
    unsigned           want_cnt;
    volatile unsigned  want_gen;        /* 0: no list yet */

    pj_thread_t       *sender;
    volatile pj_bool_t recorded;        /* there may be something new */
    volatile unsigned  waiting;
    cJSON             *boxes;           /* mailbox: messages there; locked */
} fs;

/* ---- names and lists ------------------------------------------------------ */

pj_bool_t files_name_ok(const char *name)
{
    size_t n = strlen(name);

    if (n == 0 || n > NAME_LEN || name[n - 1] == '/')
        return PJ_FALSE;
    for (size_t i = 0; i < n; i++) {
        if ((unsigned char)name[i] < 0x20 || name[i] == 0x7f || name[i] == '\\')
            return PJ_FALSE;
        if ((i == 0 || name[i - 1] == '/') && (name[i] == '.' || name[i] == '/'))
            return PJ_FALSE;
    }
    return PJ_TRUE;
}

/* One of the list; NULL: it is right */
static const char *parse_sound(const cJSON *o, sound_t *s)
{
    const cJSON *f = cJSON_GetObjectItemCaseSensitive(o, "file");
    const cJSON *h = cJSON_GetObjectItemCaseSensitive(o, "sha256");
    const cJSON *b = cJSON_GetObjectItemCaseSensitive(o, "bytes");

    if (!cJSON_IsString(f) || !files_name_ok(f->valuestring))
        return "file: a relative name";
    if (!cJSON_IsString(h) || strlen(h->valuestring) != 64 ||
        strspn(h->valuestring, "0123456789abcdef") != 64)
        return "sha256: 64 hex digits";
    if (!cJSON_IsNumber(b) || b->valuedouble < 0 || b->valuedouble > 1e9)
        return "bytes: a number";
    strcpy(s->name, f->valuestring);
    strcpy(s->sha, h->valuestring);
    s->bytes = (pj_uint64_t)b->valuedouble;
    return NULL;
}

int files_check(const cJSON *list, char *err, size_t errlen)
{
    const cJSON *o;
    unsigned i = 0;
    sound_t s;

    if (list == NULL || cJSON_IsNull(list))
        return 0;
    if (!cJSON_IsArray(list) || cJSON_GetArraySize(list) > SOUNDS_MAX) {
        pj_ansi_snprintf(err, errlen, "sounds: a list of at most %d", SOUNDS_MAX);
        return -1;
    }
    cJSON_ArrayForEach(o, list) {
        const char *why = parse_sound(o, &s);
        if (why) {
            pj_ansi_snprintf(err, errlen, "sounds[%u].%s", i, why);
            return -1;
        }
        i++;
    }
    return 0;
}

void files_want(const cJSON *list)
{
    const cJSON *o;
    sound_t *want;
    unsigned n = 0;

    if (!fs.running || !cJSON_IsArray(list))
        return;
    want = calloc((size_t)cJSON_GetArraySize(list) + 1, sizeof(*want));
    if (want == NULL)
        return;
    cJSON_ArrayForEach(o, list)
        if (parse_sound(o, &want[n]) == NULL)
            n++;
    pj_mutex_lock(fs.lock);
    free(fs.want);
    fs.want = want;
    fs.want_cnt = n;
    fs.want_gen++;
    pj_mutex_unlock(fs.lock);
}

const char *files_sounds_dir(void)
{
    return fs.running ? fs.dir : "";
}

/* ---- HTTP ----------------------------------------------------------------- */

static pj_int64_t ticks(void)
{
    pj_time_val t;

    pj_gettickcount(&t);
    return (pj_int64_t)PJ_TIME_VAL_MSEC(t);
}

/* The sound of a call comes first, on a line at home: with calls on the
 * node no more than BUSY_RATE. */
static void give_way(size_t n)
{
    if (session_count() > 0)
        pj_thread_sleep((unsigned)(n * 1000 / BUSY_RATE));
}

static int stopping(void *arg, curl_off_t a, curl_off_t b, curl_off_t c,
                    curl_off_t d)
{
    return fs.stop;
}

/* A handle for <base>/<dir>/<name> */
static CURL *request(const char *dir, const char *name)
{
    char url[1200], part[NAME_LEN + 1];
    size_t n = (size_t)pj_ansi_snprintf(url, sizeof(url), "%s/%s", fs.base, dir);
    CURL *c;

    while (*name) {
        size_t l = strcspn(name, "/");
        char *e;

        memcpy(part, name, l);
        part[l] = '\0';
        e = curl_easy_escape(NULL, part, (int)l);
        if (e == NULL)
            return NULL;
        n += (size_t)pj_ansi_snprintf(url + n, sizeof(url) - n, "/%s", e);
        curl_free(e);
        if (n >= sizeof(url))
            return NULL;
        name += l + (name[l] == '/');
    }
    c = http_new(url, settings()->control_ca);
    if (c == NULL)
        return NULL;
    curl_easy_setopt(c, CURLOPT_HTTPHEADER, fs.headers);
    curl_easy_setopt(c, CURLOPT_LOW_SPEED_LIMIT, 1L);
    curl_easy_setopt(c, CURLOPT_LOW_SPEED_TIME, (long)STALL_S);
    curl_easy_setopt(c, CURLOPT_XFERINFOFUNCTION, &stopping);
    curl_easy_setopt(c, CURLOPT_NOPROGRESS, 0L);
    return c;
}

/* ---- loading the sounds --------------------------------------------------- */

static void hex(const unsigned char *d, char out[65])
{
    for (int i = 0; i < 32; i++)
        sprintf(out + 2 * i, "%02x", d[i]);
}

static pj_bool_t file_is(const char *path, const sound_t *s)
{
    unsigned char buf[16384], d[EVP_MAX_MD_SIZE];
    char sum[65];
    struct stat st;
    EVP_MD_CTX *md;
    size_t n;
    FILE *f;

    if (stat(path, &st) != 0 || (pj_uint64_t)st.st_size != s->bytes ||
        (f = fopen(path, "rb")) == NULL)
        return PJ_FALSE;
    md = EVP_MD_CTX_new();
    EVP_DigestInit_ex(md, EVP_sha256(), NULL);
    while ((n = fread(buf, 1, sizeof(buf), f)) > 0)
        EVP_DigestUpdate(md, buf, n);
    EVP_DigestFinal_ex(md, d, NULL);
    EVP_MD_CTX_free(md);
    fclose(f);
    hex(d, sum);
    return strcmp(sum, s->sha) == 0;
}

typedef struct {
    FILE        *f;
    pj_uint64_t  left;
} sink_t;

static size_t to_file(char *data, size_t size, size_t n, void *arg)
{
    sink_t *s = arg;

    if (n > s->left)
        return 0;                       /* longer than announced */
    s->left -= n;
    give_way(n);
    return fwrite(data, size, n, s->f);
}

/* Load one sound and put it in its place at once: a call that plays the old
 * one goes on. 0, or -1 with why. */
static int load(const sound_t *s, const char *path, char why[CURL_ERROR_SIZE])
{
    char part[320], err[CURL_ERROR_SIZE] = "";
    sink_t sink = { NULL, s->bytes };
    CURLcode rc = CURLE_OUT_OF_MEMORY;
    CURL *c;
    int ok;

    pj_ansi_snprintf(part, sizeof(part), "%s/.part", fs.dir);
    sink.f = fopen(part, "wb");
    if (sink.f == NULL) {
        pj_ansi_snprintf(why, CURL_ERROR_SIZE, "cannot write: %s", strerror(errno));
        return -1;
    }
    c = request("sounds", s->name);
    if (c) {
        curl_easy_setopt(c, CURLOPT_ERRORBUFFER, err);
        curl_easy_setopt(c, CURLOPT_FAILONERROR, 1L);
        curl_easy_setopt(c, CURLOPT_WRITEFUNCTION, &to_file);
        curl_easy_setopt(c, CURLOPT_WRITEDATA, &sink);
        rc = curl_easy_perform(c);
        curl_easy_cleanup(c);
    }
    ok = fclose(sink.f) == 0;
    if (rc != CURLE_OK)
        pj_ansi_snprintf(why, CURL_ERROR_SIZE, "%s",
                         err[0] ? err : curl_easy_strerror(rc));
    else if (!ok)
        pj_ansi_snprintf(why, CURL_ERROR_SIZE, "cannot write: %s", strerror(errno));
    else if (!file_is(part, s))
        pj_ansi_snprintf(why, CURL_ERROR_SIZE, "not what was announced");
    else {
        char full[600];

        pj_ansi_snprintf(full, sizeof(full), "%s", path);
        tad_make_dirs(full);
        if (rename(part, path) == 0)
            return 0;
        pj_ansi_snprintf(why, CURL_ERROR_SIZE, "cannot write: %s", strerror(errno));
    }
    remove(part);
    return -1;
}

static pj_bool_t listed(const sound_t *list, unsigned n, const char *name)
{
    for (unsigned i = 0; i < n; i++)
        if (strcmp(list[i].name, name) == 0)
            return PJ_TRUE;
    return PJ_FALSE;
}

/* Delete what is not listed; the directory is ours alone. */
static void tidy(const char *sub, const sound_t *list, unsigned n)
{
    char path[600], name[NAME_LEN + 60];
    const struct dirent *e;
    struct stat st;
    DIR *d;

    pj_ansi_snprintf(path, sizeof(path), "%s/%s", fs.dir, sub);
    d = opendir(path);
    while (d && (e = readdir(d)) != NULL) {
        if (strcmp(e->d_name, ".") == 0 || strcmp(e->d_name, "..") == 0)
            continue;
        if (pj_ansi_snprintf(name, sizeof(name), "%s%s%s", sub, sub[0] ? "/" : "",
                             e->d_name) >= (int)sizeof(name))
            continue;
        pj_ansi_snprintf(path, sizeof(path), "%s/%s", fs.dir, name);
        if (lstat(path, &st) != 0)
            continue;
        if (S_ISDIR(st.st_mode)) {
            tidy(name, list, n);
            rmdir(path);                /* if it is empty now */
        } else if (!listed(list, n, name) && remove(path) == 0) {
            PJ_LOG(3, (THIS_FILE, "sound %s deleted", name));
        }
    }
    if (d)
        closedir(d);
}

/* Bring the directory up to the list. good: those of the last list that
 * were right, which are not read again. Returns how many are missing, or -1
 * when there is a newer list. */
static int bring_up(sound_t *list, unsigned n, unsigned gen,
                    const sound_t *good, unsigned good_cnt, cJSON *missing)
{
    int bad = 0;

    for (unsigned i = 0; i < n; i++) {
        sound_t *s = &list[i];
        char path[600], why[CURL_ERROR_SIZE];
        pj_bool_t known = PJ_FALSE;

        if (fs.stop || fs.want_gen != gen)
            return -1;
        pj_ansi_snprintf(path, sizeof(path), "%s/%s", fs.dir, s->name);
        for (unsigned j = 0; j < good_cnt && !known; j++)
            known = strcmp(good[j].name, s->name) == 0 &&
                    strcmp(good[j].sha, s->sha) == 0;
        if (known ? access(path, R_OK) == 0 : file_is(path, s))
            continue;
        if (load(s, path, why) == 0) {
            PJ_LOG(3, (THIS_FILE, "sound %s loaded", s->name));
            continue;
        }
        if (fs.stop)
            return -1;
        cJSON *m = cJSON_CreateObject();
        cJSON_AddStringToObject(m, "file", s->name);
        cJSON_AddStringToObject(m, "error", why);
        cJSON_AddItemToArray(missing, m);
        PJ_LOG(2, (THIS_FILE, "sound %s not loaded: %s", s->name, why));
        s->sha[0] = '\0';               /* not good */
        bad++;
    }
    tidy("", list, n);
    return bad;
}

static int loader(void *arg)
{
    sound_t *good = NULL;
    unsigned good_cnt = 0, done = 0, wait_s = RETRY_MIN;
    pj_int64_t again = 0;               /* 0: nothing is missing */
    pj_bool_t was_online = PJ_FALSE;

    for (; !fs.stop; pj_thread_sleep(100)) {
        sound_t *list;
        unsigned n, gen;
        cJSON *data, *missing;
        int bad;

        if (fs.online && !was_online && again)
            again = 1;
        was_online = fs.online;
        if (!fs.online || (fs.want_gen == done && (!again || ticks() < again)))
            continue;

        pj_mutex_lock(fs.lock);
        gen = fs.want_gen;
        n = fs.want_cnt;
        list = malloc((n + 1) * sizeof(*list));
        if (list)
            memcpy(list, fs.want, n * sizeof(*list));
        pj_mutex_unlock(fs.lock);
        if (list == NULL)
            continue;

        if (gen != done)
            wait_s = RETRY_MIN;
        data = cJSON_CreateObject();
        cJSON_AddNumberToObject(data, "files", n);
        missing = cJSON_AddArrayToObject(data, "missing");
        bad = bring_up(list, n, gen, good, good_cnt, missing);
        if (bad < 0) {                  /* a newer list: what was loaded is
                                         * found to be right once more */
            cJSON_Delete(data);
            free(list);
            continue;
        }
        free(good);
        good = list;
        good_cnt = n;
        done = gen;
        again = bad ? ticks() + wait_s * 1000 : 0;
        wait_s = wait_s * 2 > RETRY_MAX ? RETRY_MAX : wait_s * 2;
        fs.report(data);
    }
    free(good);
    return 0;
}

/* ---- sending messages and recordings --------------------------------------- */

/* One that is complete: <recordings dir>/<path>.wav and .json */
typedef struct {
    char path[NAME_LEN + 1];            /* voicemail/<mailbox>/<id> */
} rec_t;

typedef struct {
    rec_t    *of;
    unsigned  cnt, size;
} recs_t;

static int by_id(const void *a, const void *b)
{
    /* the id begins with the time (session_new_uuid) */
    return strcmp(strrchr(((const rec_t *)a)->path, '/'),
                  strrchr(((const rec_t *)b)->path, '/'));
}

static pj_bool_t has(const recs_t *l, const char *path)
{
    for (unsigned i = 0; i < l->cnt; i++)
        if (strcmp(l->of[i].path, path) == 0)
            return PJ_TRUE;
    return PJ_FALSE;
}

static void add(recs_t *l, const char *path)
{
    if (l->cnt == l->size) {
        unsigned size = l->size ? 2 * l->size : 64;
        rec_t *of = realloc(l->of, size * sizeof(*of));
        if (of == NULL)
            return;
        l->of = of;
        l->size = size;
    }
    pj_ansi_strxcpy(l->of[l->cnt++].path, path, sizeof(l->of->path));
}

static void full_path(char out[600], const char *path, const char *ext)
{
    pj_ansi_snprintf(out, 600, "%s/%s%s", settings()->recordings_dir, path, ext);
}

/* Both files are at the control plane. The .json goes first, in one step: it
 * is what makes it one that waits. */
static int drop(const char *path)
{
    char json[600], sent[600], wav[600];

    full_path(json, path, ".json");
    full_path(sent, path, ".sent");
    full_path(wav, path, ".wav");
    if (rename(json, sent) != 0 && errno != ENOENT) {
        PJ_LOG(1, (THIS_FILE, "cannot delete %s: %s", json, strerror(errno)));
        return -1;
    }
    remove(wav);
    remove(sent);
    return 0;
}

/* What waits in voicemail/ or rooms/ */
static void find_in(const char *kind, recs_t *out)
{
    char dir[600], path[NAME_LEN + 1];
    const struct dirent *b, *e;
    DIR *top, *box;

    full_path(dir, kind, "");
    top = opendir(dir);
    while (top && (b = readdir(top)) != NULL) {
        if (b->d_name[0] == '.')
            continue;
        pj_ansi_snprintf(path, sizeof(path), "%s/%.100s", kind, b->d_name);
        full_path(dir, path, "");
        box = opendir(dir);
        while (box && (e = readdir(box)) != NULL) {
            const char *ext = strchr(e->d_name, '.');

            if (ext == NULL || ext - e->d_name != 36)
                continue;
            pj_ansi_snprintf(path, sizeof(path), "%s/%.100s/%.36s", kind,
                             b->d_name, e->d_name);
            if (strcmp(ext, ".sent") == 0)
                drop(path);             /* stopped while deleting it */
            else if (strcmp(ext, ".json") == 0)
                add(out, path);
        }
        if (box)
            closedir(box);
    }
    if (top)
        closedir(top);
}

static size_t from_file(char *data, size_t size, size_t n, void *arg)
{
    size_t got = fread(data, size, n, arg);

    give_way(got * size);
    return got;
}

typedef struct { char text[160]; size_t len; } answer_t;

static size_t to_answer(char *data, size_t size, size_t n, void *arg)
{
    answer_t *a = arg;

    for (size_t i = 0; i < n && a->len < sizeof(a->text) - 1; i++)
        if ((unsigned char)data[i] >= 0x20)
            a->text[a->len++] = data[i];
    return size * n;
}

/* The HTTP status, 0 if there is none; why not 2xx */
static long put(const char *path, const char *ext, char *why, size_t whylen)
{
    char file[600], name[NAME_LEN + 8], err[CURL_ERROR_SIZE] = "";
    answer_t answer = { "", 0 };
    CURLcode rc = CURLE_OUT_OF_MEMORY;
    struct stat st;
    long code = 0;
    CURL *c;
    FILE *f;

    full_path(file, path, ext);
    f = fopen(file, "rb");
    if (f == NULL || fstat(fileno(f), &st) != 0) {
        pj_ansi_snprintf(why, whylen, "cannot read %.200s", file);
        if (f)
            fclose(f);
        return 400;                     /* not one to try again */
    }
    pj_ansi_snprintf(name, sizeof(name), "%s%s", path, ext);
    c = request("recordings", name);
    if (c) {
        curl_easy_setopt(c, CURLOPT_ERRORBUFFER, err);
        curl_easy_setopt(c, CURLOPT_UPLOAD, 1L);
        curl_easy_setopt(c, CURLOPT_INFILESIZE_LARGE, (curl_off_t)st.st_size);
        curl_easy_setopt(c, CURLOPT_READFUNCTION, &from_file);
        curl_easy_setopt(c, CURLOPT_READDATA, f);
        curl_easy_setopt(c, CURLOPT_WRITEFUNCTION, &to_answer);
        curl_easy_setopt(c, CURLOPT_WRITEDATA, &answer);
        rc = curl_easy_perform(c);
        if (rc == CURLE_OK)
            curl_easy_getinfo(c, CURLINFO_RESPONSE_CODE, &code);
        curl_easy_cleanup(c);
    }
    fclose(f);
    if (rc != CURLE_OK)
        pj_ansi_snprintf(why, whylen, "%s", err[0] ? err : curl_easy_strerror(rc));
    else
        pj_ansi_snprintf(why, whylen, "%ld %s", code, answer.text);
    return code;
}

static pj_bool_t taken(long code)
{
    return code >= 200 && code < 300;
}

/* Answers about this recording; all others are about the connection, the
 * token or the server, and then it is no use to go on with the next. */
static pj_bool_t refused(long code)
{
    return code == 400 || code == 409 || code == 413 || code == 422;
}

static void one_more(const char *path)
{
    char box[NAME_LEN + 1];
    const cJSON *n;

    if (strncmp(path, "voicemail/", 10) != 0)
        return;
    pj_ansi_strxcpy(box, path + 10, sizeof(box));
    box[strcspn(box, "/")] = '\0';
    pj_mutex_lock(fs.lock);
    if (fs.boxes == NULL)
        fs.boxes = cJSON_CreateObject();
    n = cJSON_GetObjectItemCaseSensitive(fs.boxes, box);
    if (n)
        cJSON_SetNumberValue((cJSON *)n, n->valuedouble + 1);
    else
        cJSON_AddNumberToObject(fs.boxes, box, 1);
    pj_mutex_unlock(fs.lock);
}

/* Send what waits. half: the one whose .wav has arrived, and the .json not
 * yet. 0, or -1: try again later, why. */
static int send_all(const recs_t *todo, recs_t *no, rec_t *half, char *why,
                    size_t whylen)
{
    for (unsigned i = 0; i < todo->cnt; i++) {
        const char *path = todo->of[i].path;
        long code = 200;

        if (fs.stop)
            return -1;
        if (has(no, path))
            continue;
        if (strcmp(half->path, path) != 0)
            code = put(path, ".wav", why, whylen);
        if (taken(code)) {
            strcpy(half->path, path);
            code = put(path, ".json", why, whylen);
            if (code == 412)            /* it has no such .wav */
                half->path[0] = '\0';
        }
        if (taken(code)) {
            one_more(path);             /* first: never one too few */
            if (drop(path) != 0)
                add(no, path);
            else
                fs.waiting--;
            PJ_LOG(3, (THIS_FILE, "%s is at the control plane", path));
        } else if (refused(code)) {
            PJ_LOG(1, (THIS_FILE, "%s stays here: %s", path, why));
            add(no, path);
        } else {
            return -1;
        }
    }
    return 0;
}

static int sender(void *arg)
{
    recs_t no = { NULL, 0, 0 };         /* refused since we connected */
    rec_t half = { "" };
    char said[256] = "";
    unsigned wait_s = RETRY_MIN;
    pj_int64_t next = 0, scan = 0;
    pj_bool_t was_online = PJ_FALSE, failed = PJ_FALSE;

    for (; !fs.stop; pj_thread_sleep(100)) {
        recs_t todo = { NULL, 0, 0 };
        char why[256] = "";
        pj_bool_t online = fs.online;

        if (online && !was_online) {
            no.cnt = 0;
            failed = PJ_FALSE;
            scan = 0;
        }
        was_online = online;
        if (!fs.recorded && ticks() < (failed && online ? next : scan))
            continue;
        fs.recorded = PJ_FALSE;
        scan = ticks() + SCAN_S * 1000;
        find_in("voicemail", &todo);
        find_in("rooms", &todo);
        fs.waiting = todo.cnt;
        /* a new one does not bring the next try forward */
        if (online && todo.cnt && !(failed && ticks() < next)) {
            qsort(todo.of, todo.cnt, sizeof(*todo.of), &by_id);
            failed = send_all(&todo, &no, &half, why, sizeof(why)) != 0;
            if (!failed) {
                wait_s = RETRY_MIN;
                said[0] = '\0';
            } else if (!fs.stop) {
                next = ticks() + wait_s * 1000;
                wait_s = wait_s * 2 > RETRY_MAX ? RETRY_MAX : wait_s * 2;
                if (strcmp(said, why) != 0)
                    PJ_LOG(2, (THIS_FILE, "%u recording(s) wait here: %s",
                               fs.waiting, why));
                strcpy(said, why);
            }
        }
        free(todo.of);
    }
    free(no.of);
    return 0;
}

void files_recorded(void)
{
    fs.recorded = PJ_TRUE;
}

unsigned files_waiting(void)
{
    return fs.waiting;
}

unsigned files_in_mailbox(const char *mailbox)
{
    const cJSON *n;
    unsigned cnt = 0;

    if (!fs.running)
        return 0;
    pj_mutex_lock(fs.lock);
    n = cJSON_GetObjectItemCaseSensitive(fs.boxes, mailbox);
    if (cJSON_IsNumber(n) && n->valuedouble > 0)
        cnt = (unsigned)n->valueint;
    pj_mutex_unlock(fs.lock);
    return cnt;
}

int files_mailboxes(const cJSON *counts)
{
    cJSON *copy;

    if (!cJSON_IsObject(counts))
        return -1;
    if (!fs.running)
        return 0;
    copy = cJSON_Duplicate(counts, 1);
    pj_mutex_lock(fs.lock);
    cJSON_Delete(fs.boxes);
    fs.boxes = copy;
    pj_mutex_unlock(fs.lock);
    return 0;
}

/* ---- lifecycle ------------------------------------------------------------ */

void files_online(pj_bool_t online)
{
    fs.online = online;
}

static int add_header(const char *name, const char *value)
{
    char line[600];
    struct curl_slist *l;

    pj_ansi_snprintf(line, sizeof(line), "%s%s", name, value);
    l = curl_slist_append(fs.headers, line);
    pj_bzero(line, sizeof(line));
    if (l == NULL)
        return -1;
    fs.headers = l;
    return 0;
}

int files_start(files_report_t report)
{
    const tad_settings_t *s = settings();
    char probe[320];
    FILE *f;
    size_t n;

    if (!s->files_remote)
        return 0;
    memset(&fs, 0, sizeof(fs));
    fs.report = report;
    /* ws://… is http://…, wss://… https://… */
    pj_ansi_snprintf(fs.base, sizeof(fs.base), "http%s", s->control_url + 2);
    fs.base[strcspn(fs.base, "?#")] = '\0';
    for (n = strlen(fs.base); n > 0 && fs.base[n - 1] == '/'; n--)
        fs.base[n - 1] = '\0';

    pj_ansi_snprintf(fs.dir, sizeof(fs.dir), "%s/sounds", s->cache_dir);
    pj_ansi_snprintf(probe, sizeof(probe), "%s/.part", fs.dir);
    tad_make_dirs(probe);
    f = fopen(probe, "wb");
    if (f == NULL) {
        PJ_LOG(1, (THIS_FILE, "cannot write in %s (TAD_CACHE_DIR): %s", fs.dir,
                   strerror(errno)));
        return -1;
    }
    fclose(f);
    remove(probe);

    curl_global_init(CURL_GLOBAL_DEFAULT);
    fs.pool = pjsua_pool_create("files", 512, 512);
    if (add_header("Tad-Node: ", s->node_id) != 0 ||
        (s->node_token[0] &&
         add_header("Authorization: Bearer ", s->node_token) != 0) ||
        pj_mutex_create_simple(fs.pool, "files", &fs.lock) != PJ_SUCCESS)
        return -1;
    fs.running = PJ_TRUE;
    if (pj_thread_create(fs.pool, "sounds", &loader, NULL, 0, 0, &fs.loader)
        != PJ_SUCCESS) {
        fs.loader = NULL;
        return -1;
    }
    if (pj_thread_create(fs.pool, "recordings", &sender, NULL, 0, 0, &fs.sender)
        != PJ_SUCCESS) {
        fs.sender = NULL;
        return -1;
    }
    return 0;
}

void files_stop(void)
{
    if (!fs.running)
        return;
    fs.stop = PJ_TRUE;
    if (fs.loader) {
        pj_thread_join(fs.loader);
        pj_thread_destroy(fs.loader);
    }
    if (fs.sender) {
        pj_thread_join(fs.sender);
        pj_thread_destroy(fs.sender);
    }
    fs.running = PJ_FALSE;
    pj_mutex_destroy(fs.lock);
    pj_pool_release(fs.pool);
    curl_slist_free_all(fs.headers);
    free(fs.want);
    cJSON_Delete(fs.boxes);
    curl_global_cleanup();
}
