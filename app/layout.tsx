import type { Metadata } from 'next';
import './globals.css';

// NAPOMENA: fontovi se sada učitavaju preko @import u globals.css (Google Fonts
// Space Grotesk / IBM Plex Sans / IBM Plex Mono). Ako si prije imao `next/font/google`
// import za Geist Sans/Mono ovdje, slobodno ga ukloni — zamijenjen je ovim.
// Ako kasnije želiš bržu/offline-sigurniju verziju, može se prebaciti na next/font/google,
// samo javi pa to srediмо zajedno.

export const metadata: Metadata = {
  title: 'AI Gateway & Studio',
  description: 'AI Agent Studio i Chat Gateway — generiranje specijaliziranih agenata i razgovor s više AI modela preko OpenRoutera.',
};

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {
  return (
    <html lang="hr">
      <body>{children}</body>
    </html>
  );
}
