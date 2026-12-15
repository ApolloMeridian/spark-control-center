import { useOutletContext } from "react-router-dom";
export function useNamespace() {
  return (
    useOutletContext<{ namespace?: string; setNamespace: (ns?: string) => void }>() ?? {
      namespace: undefined,
      setNamespace: () => {},
    }
  );
}
