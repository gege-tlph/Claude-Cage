import assert from "node:assert/strict";
import test from "node:test";
import { downloadMoments, downloadShare } from "./download-motion.mjs";

test("the ring follows the bytes of all running downloads, a file being saved counting as received", () => {
  assert.equal(downloadShare([{ state: "downloading", receivedBytes: 25, totalBytes: 100 }]), 0.25);
  assert.equal(downloadShare([
    { state: "downloading", receivedBytes: 50, totalBytes: 100 },
    { state: "saving", totalBytes: 300 },
  ]), 350 / 400);
  // Past its size or below zero, a reading stays within the file.
  assert.equal(downloadShare([{ state: "downloading", receivedBytes: 140, totalBytes: 100 }]), 1);
  assert.equal(downloadShare([{ state: "downloading", receivedBytes: -5, totalBytes: 100 }]), 0);
  // One size unknown: the short turning arc.
  assert.equal(downloadShare([
    { state: "downloading", receivedBytes: 50, totalBytes: 100 },
    { state: "downloading", receivedBytes: 10, totalBytes: 0 },
  ]), null);
  // Only files being saved, sizes unknown: full.
  assert.equal(downloadShare([{ state: "saving" }]), 1);
});

test("the arrow drops as a download starts and as one that ran is saved", () => {
  const list = (...pairs) => new Map(pairs);
  assert.deepEqual(downloadMoments(list(), list(["a", "downloading"])), { started: true, saved: false });
  assert.deepEqual(downloadMoments(list(["a", "downloading"]), list(["a", "downloading"])), { started: false, saved: false });
  assert.deepEqual(downloadMoments(list(["a", "downloading"]), list(["a", "saving"])), { started: false, saved: false });
  assert.deepEqual(downloadMoments(list(["a", "saving"]), list(["a", "saved"])), { started: false, saved: true });
  assert.deepEqual(downloadMoments(list(["a", "downloading"]), list(["a", "saved"])), { started: false, saved: true });
  // Read in later (the saved list at launch), failed or canceled: no drop.
  assert.deepEqual(downloadMoments(list(), list(["a", "saved"])), { started: false, saved: false });
  assert.deepEqual(downloadMoments(list(["a", "downloading"]), list(["a", "failed"])), { started: false, saved: false });
  assert.deepEqual(downloadMoments(list(["a", "downloading"]), list(["a", "canceled"])), { started: false, saved: false });
});
