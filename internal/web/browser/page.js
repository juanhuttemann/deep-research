// The serve page as drsh serves it (internal/web/web.go and static.go):
// index.html at /, and the stylesheet and scripts it names under /static/,
// read from the tree so the tests run the files a build would embed.
import { readFileSync } from "node:fs";

export const pageHTML = readFileSync(new URL("../index.html", import.meta.url), "utf8");

const types = { css: "text/css; charset=utf-8", js: "text/javascript; charset=utf-8" };

// staticFile is the response to a path under /static/: the file from
// internal/web/static, or a 404 for one that is not there.
export function staticFile(path) {
  const type = types[path.split(".").pop()];
  if (!type || path.includes("..")) return { status: 404, body: "" };
  try {
    return { contentType: type, body: readFileSync(new URL(".." + path, import.meta.url)) };
  } catch {
    return { status: 404, body: "" };
  }
}
