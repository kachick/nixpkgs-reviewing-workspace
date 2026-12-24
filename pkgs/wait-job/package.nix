{
  buildGo127Module,
  makeWrapper,
  lib,
  gh,
}:
buildGo127Module {
  pname = "wait-job";
  version = "0.1.0";
  src = ./.;

  vendorHash = null;

  nativeBuildInputs = [
    makeWrapper
  ];

  postInstall = ''
    wrapProgram "$out/bin/wait-job" \
      --prefix PATH : ${
        lib.makeBinPath [
          gh
        ]
      }
  '';

  meta = {
    description = "Wait until a GitHub Actions job starts or completes";
    mainProgram = "wait-job";
  };
}
