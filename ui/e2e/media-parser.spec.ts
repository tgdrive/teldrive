import { expect, test } from "@playwright/test";
import { APP_LOCALES } from "../src/lib/locales";
import { assEventText, mergeOverlapping } from "../src/lib/media/embedded-tracks/subtitle-text";
import { I18n } from "../src/lib/media/i18n";
import { parseSubtitles } from "../src/lib/media/subtitle-parser";

test("local subtitle parser accepts SRT and VTT and rejects malformed files", () => {
  for (const [fileName, content] of [
    ["captions.srt", "1\n00:00:01,000 --> 00:00:02,500\nHello"],
    ["captions.vtt", "WEBVTT\n\n00:00:01.000 --> 00:00:02.500\nHello"],
  ]) {
    const parsed = parseSubtitles(content, { fileName });
    expect(parsed.ok).toBe(true);
    if (parsed.ok) expect(parsed.cues).toMatchObject([{ start: 1, end: 2.5, text: "Hello" }]);
  }
  expect(parseSubtitles("not a subtitle", { fileName: "broken.srt" }).ok).toBe(false);
});

test("embedded ASS captions retain text but not styling or vector drawings", () => {
  expect(assEventText("0,0,Default,,0,0,0,,{\\i1}Hello{\\i0}\\NWorld")).toBe("Hello\nWorld");
  expect(assEventText("0,0,Default,,0,0,0,,{\\p1}m 0 0 l 10 10")).toBeUndefined();
  expect(assEventText("malformed")).toBeUndefined();
});

test("overlapping embedded cues merge without mutating their input", () => {
  const cues = [
    { start: 2, end: 4, text: "Second" },
    { start: 1, end: 3, text: "First" },
  ];
  expect(mergeOverlapping(cues)).toEqual([
    { start: 1, end: 2, text: "First" },
    { start: 2, end: 3, text: "First\nSecond" },
    { start: 3, end: 4, text: "Second" },
  ]);
  expect(cues[0]).toEqual({ start: 2, end: 4, text: "Second" });
});

test("ported player messages cover every supported app locale", () => {
  const english = new I18n("en").getCurrentDict();
  for (const { code } of APP_LOCALES) {
    const messages = new I18n(code).getCurrentDict();
    expect(Object.keys(messages).sort()).toEqual(Object.keys(english).sort());
    expect(Object.values(messages).every((message) => message.trim().length > 0)).toBe(true);
  }
});
