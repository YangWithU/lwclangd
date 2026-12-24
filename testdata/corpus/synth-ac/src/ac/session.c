#include "session.h"
#include "auth/auth.h"
#include "ac_log.h"
#include <string.h>

static uint32_t ac_session_next_id = 1;

void ac_session_init(ac_session_t *session, uv_loop_t *loop, uv_pipe_t *pipe,
                     auth_mode_t mode) {
  if (!session) return;
  memset(session, 0, sizeof *session);
  session->loop = loop;
  session->pipe = pipe;
  session->id = ac_session_next_id++;
  session->mode = mode;
  session->handler = auth_select_handler(mode);
}

void ac_session_set_handler(ac_session_t *session, auth_handler_fn handler) {
  if (!session) return;
  session->handler = handler;
}

auth_stage1_result_t ac_session_dispatch(ac_session_t *session,
                                         const Auth__Stage1Request *req) {
  auth_stage1_reply_t reply;
  if (!session || !req || !session->handler) return AUTH_STAGE1_REJECT;
  memset(&reply, 0, sizeof reply);
  return session->handler(session, req->username, req->password, &reply);
}

int ac_session_attach_user(ac_session_t *session, void *userdata) {
  if (!session) return AC_ERR_INVALID;
  session->userdata = userdata;
  return AC_OK;
}

int ac_session_is_rpc(const ac_session_t *session) {
  if (!session) return 0;
  return session->mode == AUTH_HANDLER_RPC;
}

void ac_session_touch(ac_session_t *session) {
  if (!session) return;
  session->id = ac_session_next_id++;
}
