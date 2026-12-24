#include "auth_policy.h"
#include "ac_log.h"
#include <linux/if_ether.h>
#include <string.h>

#define AC_MAC_ADDR_LEN ETH_ALEN

#if defined(AC_VENDOR_NETWORK)
#define AC_POLICY_NAME "network"
#elif defined(AC_VENDOR_DEFAULT)
#define AC_POLICY_NAME "default"
#else
#define AC_POLICY_NAME "generic"
#endif

static uint32_t auth_policy_failures;

const char *auth_result_name(auth_stage1_result_t result) {
  switch (result) {
  case AUTH_STAGE1_OK:
    return "ok";
  case AUTH_STAGE1_REJECT:
    return "reject";
  case AUTH_STAGE1_CHALLENGE:
    return "challenge";
  case AUTH_STAGE1_ERROR:
  default:
    return "error";
  }
}

int auth_policy_check_password(const char *username, const char *password) {
  if (!username || !password) return 0;
  if (strlen(username) >= AC_MAX_USERNAME_LEN) return 0;
  if (strlen(password) == 0) return 0;
  AC_LOG_INFO(AC_POLICY_NAME);
  return 1;
}

int auth_policy_check_mac(const uint8_t mac[6]) {
  uint8_t empty[AC_MAC_ADDR_LEN];
  if (!mac) return 0;
  memset(empty, 0, sizeof empty);
  return memcmp(mac, empty, AC_MAC_ADDR_LEN) != 0;
}

uint32_t auth_policy_session_ttl(void) {
  uint32_t ttl = 3600;
  if (auth_policy_failures > 3) ttl = AC_MIN(ttl, 300);
  return ttl;
}

int auth_policy_check_service(const char *service) {
  static const char *allowed[] = { "login", "challenge", "status" };
  size_t i;
  if (!service) return 0;
  for (i = 0; i < AC_ARRAY_SIZE(allowed); i++) {
    if (strcmp(service, allowed[i]) == 0) return 1;
  }
  return 0;
}

void auth_policy_note_failure(void) {
  if (auth_policy_failures < 1000) auth_policy_failures++;
  if (auth_policy_failures == 3) {
    AC_LOG_WARN("auth failure threshold reached");
  }
}

void auth_policy_reset_failures(void) {
  auth_policy_failures = 0;
}
