#define __IO volatile
#define __STATIC_INLINE static inline
#define __WEAK __attribute__((weak))
#define __PACKED __attribute__((packed))
#define __read_mostly __attribute__((__section__(".data..read_mostly")))
#define __aligned(x) __attribute__((aligned(x)))
#define DWORD uint32_t
#define REGISTER(name, addr) ((name) = (addr))

struct sk_buff {
    int len, *data;
    unsigned char head[16];
    unsigned int flags:3;
    int (*cb)(void *);
};

typedef struct { int x, *y; char name[8]; } point_t;
typedef struct { int a; } a_t, *b_t;
typedef union { int i; float f; } value_t;

struct outer {
    union { int x; int y; } u;
    struct foo { int z; } bar;
};

struct anon_holder {
    struct { int q; };
};

void (*signal_like(int sig))(int);
int (*fp)(int);
int *a[10];
int (*p)[10];
int (*handlers[4])(void);
int *f(int);
int *f2(int a, char *b, ...);

typedef WCHAR *PWCHAR, *LPWCH, *PWCH;

int a1, b1;
static const int sx = 1, sy = 2, *sz;
int t[] = {1, 2, 3}, u = 4;
int pval = f2(1, 0, 0), qval = 3;

struct __attribute__((packed)) packed_s {
    struct list_head node;
    int value __attribute__((unused));
};

struct trailing {
    int len __read_mostly;
    char *buf __PACKED;
    unsigned long mask __aligned(8);
    int __pad;
};

typedef enum __attribute__((packed)) { A, B } E;

__IO uint32_t CCR;
__STATIC_INLINE void delay(__IO uint32_t n) {
    while (n--) {
    }
}
__WEAK void weak_fn(void) {}

void __irq c51_isr(int x) {}

typeof(*p) val;
typeof(int) t2;

struct opaque;
struct opaque *handle;
