// gpui-kit and gpui-base as recorders: an element keeps the text drawn in it.
const el = () => {
  const texts = [];
  const e = new Proxy({}, {
    get(_t, k) {
      if (k === "texts") return texts;
      if (typeof k === "symbol" || k === "then") return undefined;
      return (...args) => {
        const add = (c) => { if (Array.isArray(c)) c.forEach(add); else if (typeof c === "string") texts.push(c); else if (c?.texts) texts.push(...c.texts); };
        if (k === "child" || k === "children") add(args[0]);
        if (k === "when" && args[0]) args[1](e);
        return e;
      };
    },
  });
  return e;
};
export class View {}
export const div = el, svg = el, v_flex = el, h_flex = el;
export const ScrollHandle = { new: () => ({ scroll_to_item() {} }) };
export const Input = { new: el };
export const InputState = { new: () => ({ on() {}, value: () => "", set_value() {}, focus() {}, blur() {}, release() {} }) };
