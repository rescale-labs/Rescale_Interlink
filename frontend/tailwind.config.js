/** @type {import('tailwindcss').Config} */
export default {
  // The dark variants are incomplete and hard to read, so they are switched off:
  // in 'class' mode they apply only under <html class="dark">, which nothing sets.
  darkMode: 'class',
  content: [
    "./index.html",
    "./src/**/*.{js,ts,jsx,tsx}",
  ],
  theme: {
    extend: {
      colors: {
        // Rescale brand colors
        rescale: {
          blue: '#007ACC',
          'blue-dark': '#005A9E',
        },
        status: {
          error: '#F44336',
        },
      },
      fontFamily: {
        sans: ['Inter', 'system-ui', '-apple-system', 'sans-serif'],
        mono: ['JetBrains Mono', 'Menlo', 'Monaco', 'monospace'],
      },
    },
  },
  plugins: [],
}
