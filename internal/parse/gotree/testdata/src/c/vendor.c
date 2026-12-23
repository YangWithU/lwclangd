#include <stdint.h>

#define __IO volatile
#define __STATIC_INLINE static inline

typedef struct {
    __IO uint32_t CR;
} Reg;

__STATIC_INLINE void delay(__IO uint32_t n) {
    while (n--) {
    }
}
