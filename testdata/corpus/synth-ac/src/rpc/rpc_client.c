#include "rpc.h"
#include "ac_log.h"
#include <stdlib.h>
#include <string.h>

typedef struct {
  uv_pipe_t pipe;
  uv_connect_t connect;
  const Auth__RpcRequest *request;
  rpc_done_cb cb;
  void *userdata;
} rpc_client_ctx_t;

static rpc_client_ctx_t *rpc_client_ctx;

static void rpc_client_on_alloc(uv_handle_t *handle, size_t suggested, uv_buf_t *buf);
static void rpc_client_on_read(uv_stream_t *stream, ssize_t nread, const uv_buf_t *buf);

static void rpc_client_on_connect(uv_connect_t *req, int status) {
  rpc_client_ctx_t *ctx = rpc_client_ctx;
  (void)req;
  if (!ctx || !ctx->cb) return;
  if (status != 0) {
    ctx->cb(AC_ERR_RPC, NULL, ctx->userdata);
    return;
  }
  if (rpc_send_frame((uv_stream_t *)&ctx->pipe,
                     (const ProtobufCMessage *)ctx->request) != AC_OK) {
    ctx->cb(AC_ERR_RPC, NULL, ctx->userdata);
    return;
  }
  uv_read_start((uv_stream_t *)&ctx->pipe, rpc_client_on_alloc, rpc_client_on_read);
}

static void rpc_client_on_alloc(uv_handle_t *handle, size_t suggested, uv_buf_t *buf) {
  (void)handle;
  buf->base = (char *)calloc(1, suggested);
  buf->len = buf->base ? suggested : 0;
}

static void rpc_client_on_read(uv_stream_t *stream, ssize_t nread, const uv_buf_t *buf) {
  rpc_client_ctx_t *ctx = rpc_client_ctx;
  (void)stream;
  if (!buf) return;
  if (nread <= 0) {
    free(buf->base);
    return;
  }
  if (ctx && ctx->cb) ctx->cb(AC_OK, NULL, ctx->userdata);
  free(buf->base);
}

int rpc_client_call(uv_loop_t *loop, const Auth__RpcRequest *request,
                    rpc_done_cb cb, void *userdata) {
  uv_pipe_t *pipe = calloc(1, sizeof *pipe);
  uv_connect_t *connect = calloc(1, sizeof *connect);
  rpc_client_ctx_t *ctx;
  if (!loop || !request || !pipe || !connect) {
    free(pipe);
    free(connect);
    return AC_ERR_BUFFER;
  }
  ctx = calloc(1, sizeof *ctx);
  if (!ctx) {
    free(pipe);
    free(connect);
    return AC_ERR_BUFFER;
  }
  ctx->request = request;
  ctx->cb = cb;
  ctx->userdata = userdata;
  rpc_client_ctx = ctx;
  uv_pipe_init(loop, pipe, 0);
  uv_pipe_connect(connect, pipe, AC_RPC_SOCKET_PATH, rpc_client_on_connect);
  return AC_OK;
}

void rpc_client_close(void) {
  rpc_client_ctx_t *ctx = rpc_client_ctx;
  if (!ctx) return;
  ctx->cb = NULL;
  ctx->userdata = NULL;
  rpc_client_ctx = NULL;
  free(ctx);
}

int rpc_client_is_connected(void) {
  return rpc_client_ctx != NULL && rpc_client_ctx->cb != NULL;
}
