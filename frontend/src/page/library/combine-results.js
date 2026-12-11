import api from "common/api";

// Freeze the list before changing membership. Mutations can remove findings
// from earlier pages and shift both group offsets and pair cursors.
export async function combineResults(filter, choices, pairs, onProgress) {
  const found = new Map();
  let cursor = "", offset = 0;
  do {
    const { data } = await api.post(pairs ? "similarity/pairs/photos" : "similarity/groups",
      { ...filter, ...(pairs ? { Cursor: cursor, Count: 250 } : { Offset: offset, Count: 1000 }) }, { timeout: 0 });
    if (pairs) {
      for (const p of data.Pairs) found.set(p.Version, { Version: p.Version, Left: p.Left.FileUID, Right: p.Right.FileUID,
        LeftHash: p.Left.Hash, RightHash: p.Right.Hash });
      cursor = data.Next || "";
    } else {
      for (const g of data.Groups) found.set(g.Version, g.Version);
      offset += data.Groups.length;
      if (!data.Groups.length || offset >= data.Total) break;
    }
  } while (!pairs || cursor);
  const result = { Applied: 0, Stacks: 0, Sequences: 0, Skipped: 0, Reasons: {} };
  const rows = [...found.entries()];
  for (let i = 0; i < rows.length; i += 25) {
    onProgress(i, rows.length);
    const batch = rows.slice(i, i + 25);
    const selected = Object.fromEntries(batch.filter(([id]) => choices[id]).map(([id]) => [id, choices[id]]));
    const payload = pairs ? { Pairs: batch.map(([,p]) => ({ ...p, Filter: filter })) } :
      { Filter: filter, Confirmations: filter.Quorum, Versions: batch.map(([id]) => id) };
    try {
      const { data } = await api.post("similarity/review/batch", { ...payload, Action: "combine", Choices: selected }, { timeout: 0 });
      for (const key of ["Applied", "Stacks", "Sequences", "Skipped"]) result[key] += data[key] || 0;
      for (const [reason, count] of Object.entries(data.Reasons || {})) result.Reasons[reason] = (result.Reasons[reason] || 0) + count;
    } catch (error) {
      result.Error = error.response?.data?.error || error.message;
      break;
    }
  }
  return result;
}
