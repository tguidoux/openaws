// Service worker for Firebase Cloud Messaging on Flutter web: shows
// notifications while the app is in the background. Fill in the config of
// your Firebase web app (same values as lib/firebase_options.dart, web).
importScripts('https://www.gstatic.com/firebasejs/10.13.2/firebase-app-compat.js');
importScripts('https://www.gstatic.com/firebasejs/10.13.2/firebase-messaging-compat.js');

firebase.initializeApp({
  apiKey: 'REPLACE_ME',
  appId: 'REPLACE_ME',
  messagingSenderId: 'REPLACE_ME',
  projectId: 'REPLACE_ME',
});

firebase.messaging().onBackgroundMessage((message) => {
  const n = message.notification || {};
  return self.registration.showNotification(n.title || 'Notification', { body: n.body, data: message.data });
});
