/**
 * Entry point of the embedded-tracks feature. Loaded on demand by the embedded-media integration; nothing
 * else imports this module statically, so it stays out of the default bundle.
 */

export type {
  AudioChoice,
  EmbeddedTracks,
  EmbeddedTracksOptions,
  PlaybackSource,
  SubtitleChoice,
  TracksSnapshot,
} from "./controller";
export { createEmbeddedTracks, subtitleId } from "./controller";
