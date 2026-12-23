#include "uv.h"
#include "ac/session.h"
#include "rpc/rpc.h"
#include "proto/auth.pb-c.h"
#include "ac_log.h"
#include <stdlib.h>

static uv_timer_t main_heartbeat;

static void on_heartbeat(uv_timer_t *timer) {
  (void)timer;
  ac_log_write(AC_LOG_LEVEL_INFO, "heartbeat");
}

static int main_start_rpc(uv_loop_t *loop) {
  if (rpc_server_init(loop, AC_RPC_SOCKET_PATH) != AC_OK) {
    AC_LOG_ERROR("rpc server init failed");
    return -1;
  }
  return 0;
}

int main(void) {
  uv_loop_t *loop = uv_default_loop();
  ac_session_t session;
  Auth__Stage1Request probe = AUTH__STAGE1_REQUEST__INIT;
  Auth__RadiusReply reply = AUTH__RADIUS_REPLY__INIT;
  (void)probe;
  (void)reply;
  if (!loop) return 1;
  if (main_start_rpc(loop) != 0) return 1;
  uv_timer_init(loop, &main_heartbeat);
  uv_timer_start(&main_heartbeat, on_heartbeat, 5000, 5000);
  ac_session_init(&session, loop, NULL, AUTH_HANDLER_RPC);
  ac_session_set_handler(&session, auth_select_handler(AUTH_HANDLER_RPC));
  uv_run(loop, UV_RUN_DEFAULT);
  return 0;
}

static void main_log_configuration(void) {
  AC_LOG_INFO(AC_PLATFORM_NAME);
  AC_LOG_INFO(AC_LIBC_NAME);
  AC_LOG_INFO(auth_version_string());
}

static int main_run_once(uv_loop_t *loop) {
  main_log_configuration();
  if (!loop) return AC_ERR_INVALID;
  return AC_OK;
}
