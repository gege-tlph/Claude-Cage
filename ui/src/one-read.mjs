// oneRead keeps a read from running beside itself. Asked for while one is
// under way, which may have left before what the caller did, one more follows
// it at once, however often it was asked. The promise is of a read that began
// after the call.
export function oneRead(read) {
  let current = null, next = null;
  const ask = () => {
    if (!current) {
      current = read().finally(() => { current = null; });
      return current;
    }
    if (!next) {
      const again = () => { next = null; return ask(); };
      next = current.then(again, again);
    }
    return next;
  };
  return ask;
}
