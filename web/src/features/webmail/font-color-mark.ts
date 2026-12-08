import { Mark } from "@tiptap/core";

export const FontColorMark = Mark.create({
  name: "textColor",
  addAttributes() {
    return {
      color: {
        default: null,
        parseHTML: (el) => el.style.color || el.getAttribute("color") || null,
        renderHTML: (attrs) => {
          if (!attrs.color) return {};
          return { style: `color: ${attrs.color}` };
        },
      },
    };
  },
  parseHTML() {
    return [{ tag: "span[style*=color]" }, { tag: "font[color]" }];
  },
  renderHTML({ HTMLAttributes }) {
    return ["span", HTMLAttributes, 0];
  },
});
