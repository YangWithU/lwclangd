/* session cpp fixture */
#include <vector>

namespace demo {

#define LIMIT 10

using Size = unsigned long;

enum class Mode {
    Fast,
    Slow
};

class Widget {
public:
    Widget(int value);
    ~Widget();
    int value() const;
    void draw(int scale);
private:
    int value_;
};

Widget::Widget(int value) : value_(value) {}

Widget::~Widget() {}

int Widget::value() const {
    return value_;
}

void Widget::draw(int scale) {
    int local = value_ * scale;
    total += local;
}

template <typename T>
T max_value(T a, T b) {
    return a > b ? a : b;
}

struct Node {
    int id;
    int weight;
};

int run(Widget *w, Node *n) {
    w->draw(2);
    int v = w->value();
    int m = max_value<int>(v, n->weight);
    const char *text = R"raw(raw text "quoted")raw";
    (void)text;
    return m + LIMIT;
}

}
