// Keep the order the user saw when applying a decision. The processed
// finding may disappear, move, or remain visible as a saved stack.
export function nextFindingIndex(keys, current, successors, index) {
  for (const successor of successors) {
    const found = keys.indexOf(successor);
    if (found !== -1) {
      return found;
    }
  }
  const position = keys.indexOf(current);
  return position === -1 ? index : position + 1;
}
