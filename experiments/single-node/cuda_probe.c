/*
 * Minimal CUDA allocation probe for the single-node Pod experiments.
 *
 * It loads the NVIDIA driver API with dlopen so the image does not need CUDA
 * headers at build time. It allocates memory in 256 MiB chunks and, with
 * --touch, writes every page before reporting ALLOCATED. Without --touch it
 * preserves the original allocation-only probe.
 *
 * --hold-seconds keeps the allocation for a normal run. On SIGTERM/SIGINT the
 * hold stops and --release-delay keeps the allocation alive for that many
 * seconds before freeing it, which creates a real gap between Pod deletion and
 * device release for the lease experiment.
 */
#define _POSIX_C_SOURCE 200809L
#include <dlfcn.h>
#include <errno.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

typedef int (*cuInit_fn)(unsigned int);
typedef int (*cuDeviceGet_fn)(int *, int);
typedef int (*cuCtxCreate_fn)(void **, unsigned int, int);
typedef int (*cuCtxDestroy_fn)(void *);
typedef int (*cuMemAlloc_fn)(unsigned long long *, size_t);
typedef int (*cuMemFree_fn)(unsigned long long);
typedef int (*cuMemGetInfo_fn)(size_t *, size_t *);
typedef int (*cuMemsetD8_fn)(unsigned long long, unsigned char, size_t);
typedef int (*cuCtxSynchronize_fn)(void);
typedef int (*cuGetErrorName_fn)(int, const char **);

static volatile sig_atomic_t stop_requested = 0;

static void on_stop(int signum) {
    (void)signum;
    stop_requested = 1;
}

static void sleep_millis(long millis) {
    struct timespec request;
    request.tv_sec = millis / 1000;
    request.tv_nsec = (millis % 1000) * 1000000L;
    while (nanosleep(&request, &request) != 0 && errno == EINTR) {
    }
}

static void sleep_until_done(double seconds, int interrupted_stops) {
    long total_millis = (long)(seconds * 1000.0);
    long elapsed = 0;
    while (elapsed < total_millis) {
        long step = total_millis - elapsed;
        if (step > 100) {
            step = 100;
        }
        sleep_millis(step);
        elapsed += step;
        if (interrupted_stops && stop_requested) {
            break;
        }
    }
}

static void sleep_full(double seconds) {
    long total_millis = (long)(seconds * 1000.0);
    long elapsed = 0;
    while (elapsed < total_millis) {
        long step = total_millis - elapsed;
        if (step > 100) {
            step = 100;
        }
        sleep_millis(step);
        elapsed += step;
    }
}

static const char *error_name(cuGetErrorName_fn get_name, int code, char *buffer, size_t size) {
    if (get_name != NULL) {
        const char *name = NULL;
        if (get_name(code, &name) == 0 && name != NULL) {
            return name;
        }
    }
    snprintf(buffer, size, "CUDA_ERROR_%d", code);
    return buffer;
}

int main(int argc, char **argv) {
    unsigned long long requested_mib = 0;
    double hold_seconds = 0.0;
    double release_delay_seconds = 0.0;
    int touch = 0;
    for (int index = 1; index < argc; index++) {
        if (strcmp(argv[index], "--mib") == 0 && index + 1 < argc) {
            requested_mib = strtoull(argv[++index], NULL, 10);
        } else if (strcmp(argv[index], "--hold-seconds") == 0 && index + 1 < argc) {
            hold_seconds = strtod(argv[++index], NULL);
        } else if (strcmp(argv[index], "--release-delay") == 0 && index + 1 < argc) {
            release_delay_seconds = strtod(argv[++index], NULL);
        } else if (strcmp(argv[index], "--touch") == 0) {
            touch = 1;
        } else {
            fprintf(stderr, "cuda-probe: unknown argument %s\n", argv[index]);
            return 2;
        }
    }
    if (requested_mib == 0) {
        fprintf(stderr, "cuda-probe: --mib must be > 0\n");
        return 2;
    }

    signal(SIGTERM, on_stop);
    signal(SIGINT, on_stop);

    void *library = dlopen("libcuda.so.1", RTLD_NOW | RTLD_LOCAL);
    if (library == NULL) {
        library = dlopen("libcuda.so", RTLD_NOW | RTLD_LOCAL);
    }
    if (library == NULL) {
        fprintf(stderr, "cuda-probe: libcuda is unavailable: %s\n", dlerror());
        return 2;
    }
    cuInit_fn cu_init = (cuInit_fn)dlsym(library, "cuInit");
    cuDeviceGet_fn cu_device_get = (cuDeviceGet_fn)dlsym(library, "cuDeviceGet");
    cuCtxCreate_fn cu_ctx_create = (cuCtxCreate_fn)dlsym(library, "cuCtxCreate_v2");
    cuCtxDestroy_fn cu_ctx_destroy = (cuCtxDestroy_fn)dlsym(library, "cuCtxDestroy_v2");
    cuMemAlloc_fn cu_mem_alloc = (cuMemAlloc_fn)dlsym(library, "cuMemAlloc_v2");
    cuMemFree_fn cu_mem_free = (cuMemFree_fn)dlsym(library, "cuMemFree_v2");
    cuMemGetInfo_fn cu_mem_info = (cuMemGetInfo_fn)dlsym(library, "cuMemGetInfo_v2");
    cuMemsetD8_fn cu_memset = (cuMemsetD8_fn)dlsym(library, "cuMemsetD8_v2");
    if (!cu_memset) {
        cu_memset = (cuMemsetD8_fn)dlsym(library, "cuMemsetD8");
    }
    cuCtxSynchronize_fn cu_sync = (cuCtxSynchronize_fn)dlsym(library, "cuCtxSynchronize");
    cuGetErrorName_fn cu_error_name = (cuGetErrorName_fn)dlsym(library, "cuGetErrorName");
    if (!cu_init || !cu_device_get || !cu_ctx_create || !cu_ctx_destroy ||
        !cu_mem_alloc || !cu_mem_free || !cu_mem_info ||
        (touch && (!cu_memset || !cu_sync))) {
        fprintf(stderr, "cuda-probe: required CUDA driver symbols are unavailable\n");
        dlclose(library);
        return 2;
    }

    char name_buffer[64];
    int code = cu_init(0);
    if (code != 0) {
        fprintf(stderr, "cuda-probe: cuInit failed: %s\n",
                error_name(cu_error_name, code, name_buffer, sizeof(name_buffer)));
        dlclose(library);
        return 2;
    }
    int device = 0;
    code = cu_device_get(&device, 0);
    if (code != 0) {
        fprintf(stderr, "cuda-probe: cuDeviceGet failed: %s\n",
                error_name(cu_error_name, code, name_buffer, sizeof(name_buffer)));
        dlclose(library);
        return 2;
    }
    void *context = NULL;
    code = cu_ctx_create(&context, 0, device);
    if (code != 0) {
        fprintf(stderr, "cuda-probe: cuCtxCreate failed: %s\n",
                error_name(cu_error_name, code, name_buffer, sizeof(name_buffer)));
        dlclose(library);
        return 2;
    }

    size_t free_before = 0;
    size_t total_before = 0;
    (void)cu_mem_info(&free_before, &total_before);

    enum { MAX_CHUNKS = 4096 };
    unsigned long long pointers[MAX_CHUNKS];
    size_t pointer_sizes[MAX_CHUNKS];
    size_t pointer_count = 0;
    unsigned long long allocated_mib = 0;
    int single = requested_mib > 32768ULL;
    code = 0;
    if (single) {
        unsigned long long pointer = 0;
        code = cu_mem_alloc(&pointer, (size_t)requested_mib * 1024ULL * 1024ULL);
        if (code == 0) {
            pointer_sizes[pointer_count] = (size_t)requested_mib * 1024ULL * 1024ULL;
            pointers[pointer_count++] = pointer;
            allocated_mib = requested_mib;
        }
    } else {
        unsigned long long remaining = requested_mib;
        while (remaining > 0 && pointer_count < MAX_CHUNKS) {
            unsigned long long chunk = remaining > 256ULL ? 256ULL : remaining;
            unsigned long long pointer = 0;
            code = cu_mem_alloc(&pointer, (size_t)chunk * 1024ULL * 1024ULL);
            if (code != 0) {
                break;
            }
            pointer_sizes[pointer_count] = (size_t)chunk * 1024ULL * 1024ULL;
            pointers[pointer_count++] = pointer;
            allocated_mib += chunk;
            remaining -= chunk;
        }
    }

    if (code != 0) {
        const char *failure = error_name(cu_error_name, code, name_buffer, sizeof(name_buffer));
        printf("ALLOCATION_FAILED code=%d name=%s allocated_mib=%llu requested_mib=%llu\n",
               code, failure, allocated_mib, requested_mib);
        fflush(stdout);
        for (size_t index = pointer_count; index > 0; index--) {
            (void)cu_mem_free(pointers[index - 1]);
        }
        (void)cu_ctx_destroy(context);
        dlclose(library);
        return 3;
    }

    if (touch) {
        unsigned long long committed_mib = 0;
        for (size_t index = 0; index < pointer_count; index++) {
            code = cu_memset(pointers[index], 0x5a, pointer_sizes[index]);
            if (code == 0) {
                code = cu_sync();
            }
            if (code != 0) {
                const char *failure = error_name(cu_error_name, code, name_buffer, sizeof(name_buffer));
                printf("COMMIT_FAILED code=%d name=%s allocated_mib=%llu committed_mib=%llu requested_mib=%llu\n",
                       code, failure, allocated_mib, committed_mib, requested_mib);
                fflush(stdout);
                for (size_t free_index = pointer_count; free_index > 0; free_index--) {
                    (void)cu_mem_free(pointers[free_index - 1]);
                }
                (void)cu_ctx_destroy(context);
                dlclose(library);
                return 4;
            }
            committed_mib += pointer_sizes[index] / (1024ULL * 1024ULL);
        }
        printf("COMMITTED mib=%llu allocated_mib=%llu\n", committed_mib, allocated_mib);
    }

    printf("ALLOCATED mib=%llu allocated_mib=%llu\n", requested_mib, allocated_mib);
    fflush(stdout);

    sleep_until_done(hold_seconds, 1);
    if (stop_requested && release_delay_seconds > 0.0) {
        sleep_full(release_delay_seconds);
    }
    for (size_t index = pointer_count; index > 0; index--) {
        (void)cu_mem_free(pointers[index - 1]);
    }
    (void)cu_ctx_destroy(context);
    dlclose(library);
    printf("RELEASED mib=%llu\n", allocated_mib);
    fflush(stdout);
    return 0;
}
