import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}

/** An inline link inside running text. */
export const textLink =
  "rounded-sm font-medium text-foreground underline underline-offset-4 hover:text-primary";
