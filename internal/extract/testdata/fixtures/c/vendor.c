#define __IO volatile
#define __STATIC_INLINE static inline
#define __WEAK __attribute__((weak))
#define __PACKED __attribute__((packed))
#define __read_mostly __attribute__((__section__(".data..read_mostly")))
#define __aligned(x) __attribute__((aligned(x)))

typedef struct {
    __IO uint32_t CR;
} Reg;

__STATIC_INLINE void delay(__IO uint32_t n) {
    while (n--) {
    }
}

__WEAK void weak_fn(void) {}

struct __attribute__((packed)) packed_s {
    int a;
};

struct trailing {
    int len __read_mostly;
    char *buf __PACKED;
    unsigned long mask __aligned(8);
    int __pad;
};

typedef enum __attribute__((packed)) { A, B } E;

__IO uint32_t CCR;
