import { type ReactNode, useCallback, useState } from "react";
import { Spinner } from "@tariboy/design-system";

export function busy(label: string) {
  return (
    <>
      <Spinner />
      {label}
    </>
  );
}

export function useChatStatus(content: ReactNode) {
  const [outside, setOutside] = useState(false);
  const observe = useCallback((node: HTMLDivElement | null) => {
    if (!node || !window.IntersectionObserver) return;
    const observer = new IntersectionObserver(([entry]) => {
      setOutside(!entry.isIntersecting);
    });
    observer.observe(node);
    return () => {
      observer.disconnect();
      setOutside(false);
    };
  }, []);
  return {
    inline: content && (
      <div className="reply chat-status" ref={observe} role="status">
        {content}
      </div>
    ),
    footer: content && outside && (
      <span className="delivery-status" aria-hidden>
        {content}
      </span>
    ),
  };
}
