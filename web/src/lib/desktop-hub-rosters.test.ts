import { describe, expect, it } from "vitest";
import { normalizedHubURL, rosterForHub } from "./desktop-hub-rosters";

describe("desktop Hub roster address matching", () => {
  it("normalizes trailing slashes and matches a verified route alias", () => {
    expect(normalizedHubURL("https://hub.example/team///")).toBe("https://hub.example/team");
    const roster = {
      url: "https://primary.example/",
      aliases: ["https://member.example/team///"],
      label: "Team Hub",
      phase: "online" as const,
      hasRoster: true,
      assistants: [],
      totalBadge: 0,
    };
    expect(rosterForHub("https://member.example/team/", [roster])).toBe(roster);
    expect(rosterForHub("https://elsewhere.example", [roster])).toBeUndefined();
  });
});
