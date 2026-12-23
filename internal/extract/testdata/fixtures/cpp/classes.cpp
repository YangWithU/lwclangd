struct Base {
    virtual int area() const = 0;
};

class Derived : public Base {
public:
    int area() const override { return 1; }
    int x;
};

struct MarkEvent {
    union {
        struct {
            int Parent;
            int Kind;
        } Start;
        struct {
            int Index;
        } Token;
    } U;
};

void locals(int n) {
    for (auto item : items) {
        int a;
    }
    for (auto [k, v] : mapping) {
        int b;
    }
    if (auto value = lookup()) {
        int c;
    }
    while (int w = next()) {
        int d;
    }
    switch (n) {
    case 1: {
        int e;
    }
    }
    {
        int inner;
    }
}
