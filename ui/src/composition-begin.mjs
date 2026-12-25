// A composition begins with the last reading of the field in focus, which can
// be older than the focus itself: the guest refuses it when a page or Tab has
// moved to another field since, and with it goes the whole phrase. The field
// is then read once more, in the same turn of the input queue, and the
// composition begins there if it is another one that takes text.
// send: one message to the guest. It throws when no field takes it.
export async function sendComposition(send, value) {
  try {
    return await send(value);
  } catch (error) {
    if (value.mode !== "begin") throw error;
    const field = await send({ mode: "status" }).catch(() => null);
    if (!field?.available || field.password || !field.context || field.context === value.context) throw error;
    return send({ ...value, context: field.context });
  }
}
