#include "rpc.h"
#include "auth/auth.h"
#include "radius/radius.h"
#include "ac/session.h"
#include "ac_log.h"
#include <stdlib.h>
#include <string.h>

static uv_pipe_t *rpc_server_pipe;
static uv_loop_t *rpc_server_loop;
static ac_session_t *rpc_server_session;

static void rpc_on_alloc(uv_handle_t *handle, size_t suggested, uv_buf_t *buf);
static void rpc_on_read(uv_stream_t *stream, ssize_t nread, const uv_buf_t *buf);
static void rpc_on_connection(uv_stream_t *server, int status);

static int rpc_dispatch_request(ac_session_t *session, const Auth__RpcRequest *req,
                                Auth__RadiusReply *reply) {
  auth_stage1_reply_t stage2;
  radius_packet_t packet;
  if (!session || !req || !reply) return AC_ERR_INVALID;
  if (auth_stage2_handle(session, req->challenge_id, req->response, &stage2) != AUTH_STAGE1_OK)
    return AC_ERR_AUTH;
  if (radius_packet_init(&packet, 2, (uint8_t)req->session_id) != AC_OK)
    return AC_ERR_AUTH;
  if (radius_build_access_accept(&packet, reply) != AC_OK) return AC_ERR_AUTH;
  return rpc_send_frame(session->pipe, (const ProtobufCMessage *)reply);
}

static void rpc_on_connection(uv_stream_t *server, int status) {
  if (status != 0) return;
  rpc_server_session = calloc(1, sizeof *rpc_server_session);
  if (!rpc_server_session) return;
  ac_session_init(rpc_server_session, rpc_server_loop, (uv_pipe_t *)server, AUTH_HANDLER_RPC);
  ac_session_set_handler(rpc_server_session, auth_select_handler(AUTH_HANDLER_RPC));
  uv_read_start(server, rpc_on_alloc, rpc_on_read);
}

static void rpc_on_alloc(uv_handle_t *handle, size_t suggested, uv_buf_t *buf) {
  (void)handle;
  buf->base = (char *)calloc(1, suggested);
  buf->len = buf->base ? suggested : 0;
}

static void rpc_on_read(uv_stream_t *stream, ssize_t nread, const uv_buf_t *buf) {
  Auth__RpcRequest req;
  Auth__RadiusReply reply = AUTH__RADIUS_REPLY__INIT;
  int rc;
  (void)stream;
  if (!buf) return;
  if (nread <= 0) {
    free(buf->base);
    return;
  }
  memset(&req, 0, sizeof req);
  rc = rpc_read_frame((const uint8_t *)buf->base, (size_t)nread, &req);
  if (rc == AC_OK && rpc_server_session) {
    rc = rpc_dispatch_request(rpc_server_session, &req, &reply);
  }
  AC_LOG_INFO(rc == AC_OK ? "rpc request handled" : "rpc request failed");
  free(buf->base);
}

int rpc_server_init(uv_loop_t *loop, const char *socket_path) {
  rpc_server_loop = loop;
  rpc_server_pipe = calloc(1, sizeof *rpc_server_pipe);
  if (!loop || !socket_path || !rpc_server_pipe) return AC_ERR_BUFFER;
  uv_pipe_init(loop, rpc_server_pipe, 0);
  if (uv_pipe_bind(rpc_server_pipe, socket_path) != 0) return AC_ERR_RPC;
  if (uv_listen((uv_stream_t *)rpc_server_pipe, RPC_SERVER_BACKLOG, rpc_on_connection) != 0)
    return AC_ERR_RPC;
  return AC_OK;
}
