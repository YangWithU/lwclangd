#ifndef AC_SESSION_H
#define AC_SESSION_H

#include <stdint.h>
#include "uv.h"
#include "auth/auth.h"
#include "auth.pb-c.h"

struct ac_session {
  uv_loop_t *loop;
  uv_pipe_t *pipe;
  uint32_t id;
  auth_mode_t mode;
  auth_handler_fn handler;
  void *userdata;
};

void ac_session_init(ac_session_t *session, uv_loop_t *loop, uv_pipe_t *pipe,
                     auth_mode_t mode);
void ac_session_set_handler(ac_session_t *session, auth_handler_fn handler);
auth_stage1_result_t ac_session_dispatch(ac_session_t *session,
                                         const Auth__Stage1Request *req);

#endif
