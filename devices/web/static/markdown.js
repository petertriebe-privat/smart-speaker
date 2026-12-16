// The assistant's answers: Markdown as DOM nodes. Never innerHTML: an answer may carry text from
// mails and web pages. Pictures are not shown (their address could carry something out), links
// only to http(s), mailto and tel.

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

// linkTarget: the address when it may be opened, else "".
export function linkTarget(address) {
  try {
    const u = new URL(address);
    return /^(https?|mailto|tel):$/.test(u.protocol) ? u.href : "";
  } catch {
    return "";
  }
}

// link: null when the address may not be opened.
function link(address) {
  const href = linkTarget(address);
  if (!href) return null;
  const a = el("a");
  a.href = href;
  a.target = "_blank";
  a.rel = "noopener noreferrer";
  a.title = href; // where it really goes
  return a;
}

const INLINE = new RegExp([
  "(`+)([^]*?[^`])\\1(?!`)",                              // 1, 2 code
  "!?\\[([^\\]\\n]*)\\]\\(<?((?:[^()\\s<>]|\\([^()\\s]*\\))+)>?(?:\\s+\"[^\"]*\")?\\)", // 3, 4 link, a picture too
  "\\*\\*(?=\\S)([^]*?\\S)\\*\\*",                        // 5 bold
  "~~(?=\\S)([^]*?\\S)~~",                                // 6 struck
  "\\*(?=[^\\s*])([^*]*?[^\\s*])\\*(?!\\*)",              // 7 italic
  "(?<![\\w])_(?=[^\\s_])([^_]*?[^\\s_])_(?!\\w)",        // 8 italic
  "(https?:\\/\\/[^\\s<>\"')\\]]*[^\\s<>\"')\\].,;:!?])", // 9 bare address
  "\\\\([\\\\`*_{}\\[\\]()#+\\-.!|~>])",                  // 10 escaped
].join("|"), "g");

function inline(parent, text, depth = 0) {
  let from = 0;
  const plain = (t) => {
    t.split("\n").forEach((line, i) => {
      if (i) parent.append(el("br"));
      if (line) parent.append(line);
    });
  };
  if (depth > 6) {
    plain(text);
    return;
  }
  for (const m of text.matchAll(INLINE)) {
    plain(text.slice(from, m.index));
    from = m.index + m[0].length;
    if (m[1]) parent.append(el("code", "", m[2].trim()));
    else if (m[4] !== undefined) {
      const a = link(m[4]);
      const label = m[3] || m[4];
      if (!a) parent.append(label);
      else {
        // an address as the label must not turn into a link inside the link
        if (/https?:\/\//.test(label)) a.textContent = label;
        else inline(a, label, depth + 1);
        parent.append(a);
      }
    } else if (m[9]) {
      const a = link(m[9]);
      if (a) a.textContent = m[9].replace(/^https?:\/\/(www\.)?/, "");
      parent.append(a || m[9]);
    } else if (m[10]) parent.append(m[10]);
    else {
      const [tag, t] = m[5] ? ["strong", m[5]] : m[6] ? ["s", m[6]] : ["em", m[7] || m[8]];
      const e = el(tag);
      inline(e, t, depth + 1);
      parent.append(e);
    }
  }
  plain(text.slice(from));
}

const FENCE = /^\s*(```+|~~~+)\s*([\w+#.-]*)/;
const HEADING = /^ {0,3}(#{1,6})\s+(.*?)\s*#*$/;
const ITEM = /^(\s*)([-*+•]|\d{1,9}[.)])\s+(.*)$/;
const RULE = /^ {0,3}([-*_])(\s*\1){2,}\s*$/;
const DIVIDER = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;

function cells(row) {
  return row.trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
}

function codeBlock(text, language) {
  const box = el("div", "code");
  const pre = el("pre");
  const code = el("code", "", text);
  pre.tabIndex = 0; // scrolls with the keyboard
  if (language) code.dataset.language = language;
  pre.append(code);
  const copy = el("button", "quiet", "Kopieren");
  copy.type = "button";
  copy.dataset.copy = "code";
  box.append(pre, copy);
  return box;
}

const indentOf = (line) => line.match(/^\s*/)[0].length;

function list(lines) {
  const first = lines[0].match(ITEM);
  const ordered = /\d/.test(first[2]);
  const out = el(ordered ? "ol" : "ul");
  if (ordered && parseInt(first[2], 10) !== 1) out.start = parseInt(first[2], 10);
  const items = [];
  for (const line of lines) {
    const m = line.match(ITEM);
    const item = items[items.length - 1];
    if (m && m[1].length <= first[1].length + 1) items.push({ text: [m[3]], rest: [] });
    else if (item.rest.length || m || FENCE.test(line) || !line.trim()) item.rest.push(line);
    else item.text.push(line.trim());
  }
  for (const { text, rest } of items) {
    const li = el("li");
    inline(li, text.join("\n"));
    const filled = rest.filter((l) => l.trim());
    if (filled.length) {
      const indent = Math.min(...filled.map(indentOf));
      blocks(li, rest.map((l) => l.slice(indent)));
    }
    out.append(li);
  }
  return out;
}

function table(lines) {
  const box = el("div", "table"), t = el("table"), head = el("tr"), thead = el("thead"), body = el("tbody");
  const columns = cells(lines[0]), right = cells(lines[1]).map((c) => /^-+:$/.test(c.trim()));
  columns.forEach((c, n) => {
    const th = el("th");
    if (right[n]) th.className = "right";
    th.scope = "col";
    inline(th, c);
    head.append(th);
  });
  for (const line of lines.slice(2)) {
    const tr = el("tr");
    const row = cells(line);
    columns.forEach((_, n) => {
      const td = el("td");
      if (right[n]) td.className = "right";
      inline(td, row[n] || "");
      tr.append(td);
    });
    body.append(tr);
  }
  thead.append(head);
  t.append(thead, body);
  box.append(t);
  return box;
}

function blocks(parent, lines) {
  let i = 0;
  // take: the lines from here on while go says so
  const take = (go) => {
    const from = i;
    while (i < lines.length && go(lines[i], i - from)) i++;
    return lines.slice(from, i);
  };
  while (i < lines.length) {
    const line = lines[i];
    let m;
    if (!line.trim()) i++;
    else if ((m = line.match(FENCE))) {
      i++;
      const indent = indentOf(line);
      const body = take((l) => !l.trim().startsWith(m[1]));
      i++; // the end; a fence still being written has none
      parent.append(codeBlock(body.map((l) => l.slice(Math.min(indent, indentOf(l)))).join("\n"), m[2]));
    } else if ((m = line.match(HEADING))) {
      const e = el("h" + Math.min(5, m[1].length + 2));
      inline(e, m[2]);
      parent.append(e);
      i++;
    } else if (RULE.test(line)) {
      parent.append(el("hr"));
      i++;
    } else if (/^\s*>/.test(line)) {
      const e = el("blockquote");
      blocks(e, take((l) => /^\s*>/.test(l)).map((l) => l.replace(/^\s*> ?/, "")));
      parent.append(e);
    } else if (line.includes("|") && i + 1 < lines.length && lines[i + 1].includes("-") && DIVIDER.test(lines[i + 1])) {
      parent.append(table(take((l, n) => n < 2 || l.includes("|"))));
    } else if (ITEM.test(line)) {
      const ordered = /\d/.test(line.match(ITEM)[2]), base = indentOf(line);
      parent.append(list(take((l, n) => {
        if (n === 0) return true;
        if (!l.trim()) { // an empty line ends it, unless the list goes on after it
          const next = lines.slice(i + 1).find((x) => x.trim());
          return !!next && (ITEM.test(next) || indentOf(next) > base);
        }
        const item = l.match(ITEM);
        if (item) return indentOf(l) > base + 1 || /\d/.test(item[2]) === ordered; // another kind: another list
        return indentOf(l) > base || !!lines[i - 1].trim() && !HEADING.test(l) && !FENCE.test(l);
      })));
    } else {
      const p = el("p");
      inline(p, take((l, n) => n === 0 || l.trim() && !FENCE.test(l) && !HEADING.test(l) && !ITEM.test(l) && !/^\s*>/.test(l)).join("\n"));
      parent.append(p);
    }
  }
}

// render puts text as Markdown into parent.
export function render(parent, text) {
  const out = document.createDocumentFragment();
  blocks(out, text.replace(/\r\n?/g, "\n").replace(/\t/g, "    ").split("\n"));
  parent.replaceChildren(out);
}
