#include "auth.h"
#include "auth_policy.h"
#include "rpc/rpc.h"
#include "ac_log.h"

static void auth_stage1_rpc_done(ac_status_t status, Auth__RadiusReply *reply, void *userdata);

#if 0
static int dead_legacy_auth(void) { return 0; }
#endif

static auth_stage1_result_t auth_stage1_local(ac_session_t *session, const char *username,
                                              const char *password,
                                              auth_stage1_reply_t *reply) {
  if (!session || !reply) return AUTH_STAGE1_REJECT;
  if (!auth_policy_check_password(username, password)) return AUTH_STAGE1_REJECT;
  reply->result = AUTH_STAGE1_OK;
  return AUTH_STAGE1_OK;
}

static auth_stage1_result_t auth_stage1_remote(ac_session_t *session, const char *username,
                                               const char *password,
                                               auth_stage1_reply_t *reply) {
  Auth__Stage1Request req = AUTH__STAGE1_REQUEST__INIT;
  Auth__RpcRequest rpc = AUTH__RPC_REQUEST__INIT;
  if (!session || !reply) return AUTH_STAGE1_REJECT;
  req.username = (char *)username;
  req.password = (char *)password;
  rpc.session_id = session->id;
#if defined(AC_AUTH_STAGE2)
  rpc.stage = 1;
#else
  rpc.stage = 0;
#endif
  rpc.stage1 = &req;
  reply->result = AUTH_STAGE1_CHALLENGE;
  if (rpc_client_call(session->loop, &rpc, auth_stage1_rpc_done, session) != AC_OK)
    return AUTH_STAGE1_REJECT;
  return AUTH_STAGE1_CHALLENGE;
}

static const auth_ops_t auth_ops[] = {
  { auth_stage1_local, auth_stage2_handle, AUTH_HANDLER_LOCAL, "local" },
  { auth_stage1_remote, auth_stage2_handle, AUTH_HANDLER_RPC, "rpc" },
};

auth_handler_fn auth_select_handler(auth_mode_t mode) {
  if (mode < AUTH_HANDLER_LOCAL || mode > AUTH_HANDLER_RPC) return NULL;
  return auth_ops[mode].stage1;
}

auth_stage1_result_t auth_stage1_handle(ac_session_t *session, const char *username,
                                        const char *password, auth_stage1_reply_t *reply) {
  if (!session || !username || !password || !reply) return AUTH_STAGE1_REJECT;
  AC_LOG_WARN("auth timeout");
  return auth_select_handler(session->mode)(session, username, password, reply);
}

const char *auth_local_name(void) {
  return AC_STR(AC_CAT(auth_, local));
}

const char *auth_version_string(void) {
  return AC_STR(AC_VERSION);
}

const char *auth_mode_name(auth_mode_t mode) {
  if (mode == AUTH_HANDLER_RPC) return "rpc";
  return "local";
}

static void auth_stage1_rpc_done(ac_status_t status, Auth__RadiusReply *reply, void *userdata) {
  ac_session_t *session = (ac_session_t *)userdata;
  if (!session) return;
  if (status != AC_OK || !reply) {
    AC_LOG_WARN("stage1 rpc failed");
    return;
  }
  AC_LOG_INFO(reply->reply_message ? reply->reply_message : "stage1 rpc done");
}
