#ifndef AUTH_POLICY_H
#define AUTH_POLICY_H

#include <stdint.h>
#include "auth_result.h"

int auth_policy_check_password(const char *username, const char *password);
int auth_policy_check_mac(const uint8_t mac[6]);
uint32_t auth_policy_session_ttl(void);

#endif
