import { describe, expect, it } from "vitest";
import { slug } from "./slug";

describe("slug", () => {
  it.each([
    ["Order shipped", "_", "order_shipped"],
    ["  Café & Co. ", "-", "cafe-co"],
    ["a".repeat(62) + " b", "-", "a".repeat(62)],
    ["हिन्दी", "-", "x"],
    ["!!!", "_", "x"],
  ] as const)("%s", (name, sep, want) => expect(slug(name, sep, "x")).toBe(want));
});
