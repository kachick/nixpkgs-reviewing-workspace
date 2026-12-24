{
  buildGo127Module,
  makeWrapper,
  lib,
  gh,
}:
buildGo127Module {
  pname = "watch-report";
  version = "0.1.0";
  src = ./.;

  vendorHash = null;

  nativeBuildInputs = [
    makeWrapper
  ];

  postInstall = ''
    wrapProgram "$out/bin/watch-report" \
      --prefix PATH : ${
        lib.makeBinPath [
          gh
        ]
      }
  '';

  meta = {
    description = "Watch nixpkgs-review jobs and update a report issue as results arrive";
    mainProgram = "watch-report";
  };
}
