#include <stdlib.h>
#include <stdio.h>
#include "quickjs.h"

// No standard-library modules or guest file system. The only custom import
// accepts one bounded utility invocation in the currently executing scope.
__attribute__((import_module("env"), import_name("hook_utility")))
extern int hook_utility(const char *, size_t, char *, size_t);

static JSRuntime *runtime;
static JSContext *context;

static JSValue utility(JSContext *ctx, JSValueConst self, int argc, JSValueConst *argv) {
    if (argc != 1) return JS_UNDEFINED;
    size_t length;
    const char *input = JS_ToCStringLen(ctx, &length, argv[0]);
    if (!input) return JS_EXCEPTION;
    const size_t capacity = 128 * 1024;
    char *buffer = js_malloc(ctx, capacity);
    if (!buffer) {
        JS_FreeCString(ctx, input);
        return JS_EXCEPTION;
    }
    int written = hook_utility(input, length, buffer, capacity);
    JS_FreeCString(ctx, input);
    JSValue value = written < 0 ? JS_UNDEFINED : JS_NewStringLen(ctx, buffer, written);
    js_free(ctx, buffer);
    return value;
}

int qjs_init_argv(int argc, char **argv) {
    runtime = JS_NewRuntime();
    if (!runtime) return -1;
    JS_SetMaxStackSize(runtime, 512 * 1024);
    context = JS_NewContext(runtime);
    if (!context) return -1;
    JSValue global = JS_GetGlobalObject(context);
    int result = JS_SetPropertyStr(context, global, "__hostUtility",
        JS_NewCFunction(context, utility, "__hostUtility", 1));
    JS_FreeValue(context, global);
    return result < 0 ? -1 : 0;
}

JSContext *qjs_get_context(void) { return context; }

void qjs_destroy(void) {
    JS_FreeContext(context);
    JS_FreeRuntime(runtime);
}

void qjs_free_value(JSContext *ctx, JSValue value) { JS_FreeValue(ctx, value); }

int qjs_drain(void) {
    JSContext *ctx;
    int status;
    while ((status = JS_ExecutePendingJob(runtime, &ctx)) > 0) {}
    return status;
}

void js_std_dump_error(JSContext *ctx) {
    JSValue error = JS_GetException(ctx);
    const char *text = JS_ToCString(ctx, error);
    fprintf(stderr, "%s\n", text ? text : "QuickJS error");
    JS_FreeCString(ctx, text);
    JSValue stack = JS_GetPropertyStr(ctx, error, "stack");
    if (JS_IsString(stack)) {
        text = JS_ToCString(ctx, stack);
        if (text) fprintf(stderr, "%s\n", text);
        JS_FreeCString(ctx, text);
    }
    JS_FreeValue(ctx, stack);
    JS_FreeValue(ctx, error);
}
