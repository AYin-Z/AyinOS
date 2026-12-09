import type { Matter } from "./models";

export function shortID(id: string): string {
  const tail = id.slice(id.lastIndexOf("-") + 1);
  return `#${(tail.length >= 6 ? tail : id).slice(0, 6)}`;
}

export function humanTitle(matter: Matter): string {
  const title = matter.title?.trim();
  if (title && title !== "Feishu thread" && title !== matter.id && !/^matter-[a-z\d]{20,}$/i.test(title)) return title;
  const preview = matter.preview?.replace(/\s+/g, " ").trim();
  return preview ? Array.from(preview).slice(0, 36).join("") : "未命名对话";
}

export function envoyTitle(title?: string): string {
  return title === "秘书 / 总控" ? "秘书" : title || "参谋";
}

export function spaceTitle(space?: string): string {
  if (!space) return "";
  const [kind, name] = space.split(":", 2);
  if (kind === "owner") return "个人";
  if (kind === "external") return "外部空间";
  if (kind === "project") return `项目 · ${name}`;
  return space;
}
