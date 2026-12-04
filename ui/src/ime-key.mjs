// A key pressed while an input method composes text (Chinese pinyin, Japanese
// kana) belongs to the composition: Enter commits the letters, arrows pick a
// candidate. Some browsers report it only as keyCode 229.
export function composingKey(event) {
  return Boolean(event?.isComposing) || event?.keyCode === 229;
}
