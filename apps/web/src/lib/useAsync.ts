// Loading something for a view: the data, whether it is loading, and a
// readable error (errMsg), with answers that arrive after the inputs changed
// (or the view went away) dropped instead of overwriting newer ones.
import { useCallback, useEffect, useRef, useState, type DependencyList } from "react";
import { errMsg } from "./errors";

export type AsyncState<T> = {
  data: T | undefined;
  loading: boolean;
  /** "" when the last load worked */
  error: string;
  /** loads again (keeps the data shown meanwhile) */
  reload: () => void;
  /** replaces the data (after a change the view made itself) */
  setData: (d: T | undefined | ((prev: T | undefined) => T | undefined)) => void;
};

/** Runs load when deps change; see AsyncState. */
export function useAsync<T>(load: () => Promise<T>, deps: DependencyList): AsyncState<T> {
  const [data, setData] = useState<T | undefined>(undefined);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [n, setN] = useState(0);
  const fn = useRef(load);
  fn.current = load;
  useEffect(() => {
    let current = true; // false once the inputs changed or the view went away
    setLoading(true);
    fn.current().then(
      (d) => {
        if (!current) return;
        setData(d);
        setError("");
        setLoading(false);
      },
      (e) => {
        if (!current) return;
        setError(errMsg(e));
        setLoading(false);
      },
    );
    return () => {
      current = false;
    };
    // deps is the caller's own list (as with useEffect); load is read through fn
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, n]);
  const reload = useCallback(() => setN((x) => x + 1), []);
  return { data, loading, error, reload, setData };
}
